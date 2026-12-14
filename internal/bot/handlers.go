package bot

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/pad0nak/vpnelka/internal/links"
	"github.com/pad0nak/vpnelka/internal/service"
	"github.com/pad0nak/vpnelka/internal/store"
	"github.com/pad0nak/vpnelka/internal/yookassa"
)

// Handlers — бизнес-логика бота поверх стора и биллинга.
type Handlers struct {
	db        *store.DB
	bill      *service.Billing
	bot       *Bot
	log       *slog.Logger
	yk        *yookassa.Client // nil → оплата ссылками не работает
	publicURL string           // base URL панели для return_url
	adminChat int64            // TG-id админа для служебных уведомлений; 0 — выкл
}

// SetAdminChat включает служебные уведомления админу в Telegram.
func (h *Handlers) SetAdminChat(chatID int64) { h.adminChat = chatID }

func NewHandlers(db *store.DB, bill *service.Billing, b *Bot, log *slog.Logger, yk *yookassa.Client, publicURL string) *Handlers {
	return &Handlers{db: db, bill: bill, bot: b, log: log, yk: yk, publicURL: publicURL}
}

// Run запускает Long Polling до отмены ctx.
func (h *Handlers) Run(ctx context.Context) error {
	username, err := h.bot.Me(ctx)
	if err != nil {
		return fmt.Errorf("getMe: %w", err)
	}
	h.log.Info("bot started", "username", username)

	offset := 0
	for {
		updates, err := h.bot.GetUpdates(ctx, offset)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			h.log.Warn("getUpdates failed", "err", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(3 * time.Second):
			}
			continue
		}
		for _, u := range updates {
			offset = u.UpdateID + 1
			h.handle(ctx, u)
		}
	}
}

func (h *Handlers) handle(ctx context.Context, u Update) {
	defer func() {
		if r := recover(); r != nil {
			h.log.Error("panic in handler", "panic", r)
		}
	}()

	switch {
	case u.Message != nil && u.Message.From != nil:
		h.handleMessage(ctx, u)
	case u.CallbackQuery != nil:
		h.handleCallback(ctx, u)
	}
}

// SendMessageE — отправка с логированием ошибок (обёртка для устойчивости).
func (h *Handlers) SendMessageE(ctx context.Context, chatID int64, text string, keyboard any) {
	if err := h.bot.SendMessage(ctx, chatID, text, keyboard); err != nil {
		h.log.Warn("telegram send failed", "chat", chatID, "err", err)
	}
}

func (h *Handlers) handleMessage(ctx context.Context, u Update) {
	chatID := u.Message.Chat.ID
	from := u.Message.From
	text := strings.TrimSpace(u.Message.Text)

	// Регистрируем/находим пользователя по telegram ID.
	vu, err := h.db.Users.GetByTelegramID(from.ID)
	if err == store.ErrNotFound {
		id, cerr := h.db.Users.Create(&store.VpnUser{TelegramID: &from.ID, Note: "@" + from.Username})
		if cerr != nil {
			h.log.Error("create user", "err", cerr)
			return
		}
		vu, err = h.db.Users.Get(id)
	}
	if err != nil {
		h.log.Error("get user", "err", err)
		return
	}

	switch {
	case text == "/start":
		h.sendStart(ctx, chatID, vu.ID)
	case text == "/my":
		h.sendMySubs(ctx, chatID, vu.ID)
	default:
		h.SendMessageE(ctx, chatID, "Команды: /start — купить VPN, /my — мои подписки", nil)
	}
}

// sendStart — приветствие при первом контакте, иначе сразу тарифы.
func (h *Handlers) sendStart(ctx context.Context, chatID, vpnUserID int64) {
	hasActive := false
	if subs, err := h.db.Subs.ListActive(); err == nil {
		for _, s := range subs {
			if s.VpnUserID == vpnUserID && s.ExpiresAt.After(time.Now()) {
				hasActive = true
				break
			}
		}
	}
	if !hasActive {
		h.SendMessageE(ctx, chatID,
			"Привет! Это VPN, который работает без танцев с настройками: оплата картой, ссылка приходит в этот чат, подключение — в приложении Happ за минуту.\n\n"+
				"• /start — тарифы и оплата\n• /my — моя подписка\n\nПоддержка — пишите сюда, ответим.", nil)
	}
	h.sendTariffMenu(ctx, chatID, vpnUserID)
}

// HandleUpdateForTest — прямой вызов обработчика (мимо polling-цикла).
func (h *Handlers) HandleUpdateForTest(ctx context.Context, u Update) { h.handle(ctx, u) }

func (h *Handlers) sendTariffMenu(ctx context.Context, chatID, vpnUserID int64) {
	tariffs, err := h.db.Tariffs.List(true)
	if err != nil || len(tariffs) == 0 {
		h.SendMessageE(ctx, chatID, "Тарифы заканчиваются? Уже чиним, зайдите через пару минут.", nil)
		return
	}
	var rows [][]map[string]string
	for _, t := range tariffs {
		rows = append(rows, []map[string]string{{
			"text":          fmt.Sprintf("%s — %s ₽ (%d дн.)", t.Name, rub(t.PriceKop), t.Days),
			"callback_data": fmt.Sprintf("buy:%d:%d", t.ID, vpnUserID),
		}})
	}
	kb := map[string]any{"inline_keyboard": rows}
	h.SendMessageE(ctx, chatID, "VPN без сложной настройки: выбираете тариф, оплачиваете картой, получаете ссылку — и подключаетесь в приложении Happ за минуту.\n\nВыберите тариф:", kb)
}

func (h *Handlers) sendMySubs(ctx context.Context, chatID, vpnUserID int64) {
	subs, err := h.db.Subs.ListActive()
	if err != nil {
		h.SendMessageE(ctx, chatID, "Что-то сломалось на нашей стороне — уже разбираемся. Попробуйте ещё раз через минуту.", nil)
		return
	}
	var mine []store.Subscription
	for _, s := range subs {
		if s.VpnUserID == vpnUserID {
			mine = append(mine, s)
		}
	}
	if len(mine) == 0 {
		h.SendMessageE(ctx, chatID, "Активных подписок нет. /start — купить", nil)
		return
	}
	var b strings.Builder
	for _, s := range mine {
		days := int(time.Until(s.ExpiresAt).Hours() / 24)
		if days < 0 {
			days = 0
		}
		if days <= 3 {
			fmt.Fprintf(&b, "• Подписка #%d — ⚠️ осталось %d дн. (до %s), не забудьте продлить\n", s.ID, days, s.ExpiresAt.Format("02.01.2006"))
		} else {
			fmt.Fprintf(&b, "• Подписка #%d — осталось %d дн. (до %s)\n", s.ID, days, s.ExpiresAt.Format("02.01.2006"))
		}
	}
	kb := map[string]any{"inline_keyboard": [][]map[string]string{
		{{"text": "Продлить", "callback_data": "renew"}},
	}}
	// статус автопродления показываем, только если есть чем платить
	if vu, err := h.db.Users.Get(vpnUserID); err == nil && vu.PaymentMethodID != "" {
		state := "выключено"
		if vu.Autopay {
			state = "включено ✅"
		}
		kb["inline_keyboard"] = append(kb["inline_keyboard"].([][]map[string]string),
			[]map[string]string{{"text": "Автопродление: " + state, "callback_data": "autopay"}})
	}
	h.SendMessageE(ctx, chatID, strings.TrimRight(b.String(), "\n"), kb)
}

func (h *Handlers) handleCallback(ctx context.Context, u Update) {
	cb := u.CallbackQuery
	_ = h.bot.AnswerCallback(ctx, cb.ID, "")

	// Переключатель автопродления.
	if cb.Data == "autopay" {
		vu, err := h.db.Users.GetByTelegramID(cb.From.ID)
		if err != nil {
			h.SendMessageE(ctx, chatOf(u), "Отправьте /start, чтобы выбрать тариф", nil)
			return
		}
		newState := !vu.Autopay
		if err := h.db.Users.SetAutopay(vu.ID, newState); err != nil {
			h.SendMessageE(ctx, chatOf(u), "Не получилось, попробуйте позже", nil)
			return
		}
		if newState {
			h.SendMessageE(ctx, chatOf(u), "✅ Автопродление включено: спишем оплату за день до окончания подписки.", nil)
		} else {
			h.SendMessageE(ctx, chatOf(u), "Автопродление выключено. Продлевайте вручную через «Моя подписка».", nil)
		}
		h.sendMySubs(ctx, chatOf(u), vu.ID)
		return
	}

	// «Продлить» из напоминания об окончании подписки.
	if cb.Data == "renew" {
		vu, err := h.db.Users.GetByTelegramID(cb.From.ID)
		if err != nil {
			h.SendMessageE(ctx, chatOf(u), "Отправьте /start, чтобы выбрать тариф", nil)
			return
		}
		h.sendTariffMenu(ctx, chatOf(u), vu.ID)
		return
	}

	parts := strings.SplitN(cb.Data, ":", 3)
	if len(parts) != 3 || parts[0] != "buy" {
		return
	}
	var tariffID int64
	fmt.Sscanf(parts[1], "%d", &tariffID)
	var vpnUserID int64
	fmt.Sscanf(parts[2], "%d", &vpnUserID)

	orderID, err := h.bill.CreateOrder(vpnUserID, tariffID)
	if err != nil {
		h.log.Warn("create order", "err", err)
		h.SendMessageE(ctx, chatOf(u), "Не удалось создать заказ, попробуйте позже", nil)
		return
	}

	// ЮKassa: создаём платёж и даём ссылку на оплату.
	if h.yk == nil {
		_ = h.bot.SendMessage(ctx, chatOf(u),
			fmt.Sprintf("Заказ #%d создан, но оплата не настроена на сервере.", orderID), nil)
		return
	}
	payID, url, err := h.yk.CreatePayment(ctx,
		fmt.Sprintf("order-%d", orderID), // стабильный ключ идемпотентности по заказу
		amountKop(tariffID, h.db),
		fmt.Sprintf("VPNelka — заказ #%d", orderID),
		h.publicURL+"/paid")
	if err != nil {
		// Один ретрай: у ЮKassa ключ идемпотентности стабилен, повтор безопасен.
		ctx2, cancel2 := context.WithTimeout(context.Background(), 15*time.Second)
		payID, url, err = h.yk.CreatePayment(ctx2,
			fmt.Sprintf("order-%d", orderID), amountKop(tariffID, h.db),
			fmt.Sprintf("VPNelka — заказ #%d", orderID), h.publicURL+"/paid")
		cancel2()
	}
	if err != nil {
		h.log.Warn("create payment", "order", orderID, "err", err)
		h.SendMessageE(ctx, chatOf(u), "Платёжная система недоступна, попробуйте позже", nil)
		return
	}
	if _, err := h.db.Payments.Create(orderID, "yookassa", payID); err != nil {
		h.log.Error("save payment", "err", err)
		return
	}
	h.SendMessageE(ctx, chatOf(u), "Оплатите по ссылке (действует 24 часа):\n"+url, nil)
}

// amountKop — цена тарифа в копейках для создания платежа.
func amountKop(tariffID int64, db *store.DB) int64 {
	t, err := db.Tariffs.Get(tariffID)
	if err != nil {
		return 0
	}
	return t.PriceKop
}

func chatOf(u Update) int64 {
	if u.Message != nil {
		return u.Message.Chat.ID
	}
	if u.CallbackQuery != nil {
		return u.CallbackQuery.From.ID
	}
	return 0
}

// NotifyFulfilled — хук для Billing.OnFulfilled: шлёт юзеру ссылку подписки.
// Ретраи с паузой: Telegram может мигнуть, а сообщение — единственное с конфигом.
func (h *Handlers) NotifyFulfilled(vpnUserID, subID int64, grantedDays int) {
	vu, err := h.db.Users.Get(vpnUserID)
	if err != nil || vu.TelegramID == nil {
		return // юзер без telegram — молча
	}
	// Продление определяем по сроку: при продлении к старой дате добавлены дни,
	// значит остаток больше только что выданного.
	renewed := false
	if s, serr := h.db.Subs.Get(subID); serr == nil {
		renewed = s.ExpiresAt.After(time.Now().AddDate(0, 0, grantedDays).Add(time.Hour))
	}
	msg, kb := h.subMessage(subID, renewed)
	if msg == "" {
		return
	}
	for attempt := 0; attempt < 3; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := h.bot.SendMessage(ctx, *vu.TelegramID, msg, kb)
		cancel()
		if err == nil {
			return
		}
		h.log.Warn("telegram send failed", "chat", *vu.TelegramID, "attempt", attempt+1, "err", err)
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second) // 2s, 4s
	}
	h.log.Error("notify user failed after retries", "user", vpnUserID, "sub", subID)
}

// NotifyGrantFailed — служебное сообщение админу: заказ оплачен, выдача застряла.
func (h *Handlers) NotifyGrantFailed(orderID, vpnUserID int64, cause error) {
	if h.adminChat == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msg := fmt.Sprintf("⚠️ Заказ #%d оплачен, но подписка не выдана.\nЮзер: %d\nПричина: %v\n\nПроверьте ноду/инбаунд и подтвердите заказ в админке.", orderID, vpnUserID, cause)
	h.SendMessageE(ctx, h.adminChat, msg, nil)
}

// subMessage — текст выдачи; renewed=true → сообщение о продлении.
// Возвращает текст и клавиатуру (кнопка импорта в Happ).
func (h *Handlers) subMessage(subID int64, renewed bool) (string, map[string]any) {
	s, err := h.db.Subs.Get(subID)
	if err != nil {
		return "", nil
	}
	inb, err := h.db.Inbounds.Get(s.InboundID)
	if err != nil {
		return "", nil
	}
	node, err := h.db.Nodes.Get(inb.NodeID)
	if err != nil || node.Host == "" {
		return "", nil
	}
	vlessURL := links.FromInbound(s.UUID, node.Host, node.Name, inb).URL()
	var b strings.Builder
	if renewed {
		fmt.Fprintf(&b, "✅ Подписка продлена до %s — спасибо!\n\n", s.ExpiresAt.Format("02.01.2006"))
		b.WriteString("Ссылка и приложение остались прежними, переподключаться не нужно. Если меняете устройство — ссылка ниже.\n\n")
	} else {
		fmt.Fprintf(&b, "✅ VPN активен до %s!\n\n", s.ExpiresAt.Format("02.01.2006"))
		b.WriteString("Импортируйте в приложение (Happ, v2rayNG):\n\n")
	}
	b.WriteString(vlessURL + "\n\n")
	fmt.Fprintf(&b, "Или URL подписки: %s/s/%s", h.publicURL, s.UUID)
	// Telegram не пускает happ:// в кнопки — ведём на страницу подписки
	// (там QR для импорта с другого устройства).
	kb := map[string]any{"inline_keyboard": [][]map[string]string{
		{{"text": "QR и ссылки для других устройств", "url": h.publicURL + "/s/" + s.UUID}},
	}}
	return b.String(), kb
}

// rub — копейки → строка рублей.
func rub(kop int64) string {
	return fmt.Sprintf("%d.%02d", kop/100, kop%100)
}

// RefillDue — напоминания юзерам о скором окончании подписки (по разу на подписку).
// Возвращает число отправленных напоминаний.
func (h *Handlers) RefillDue(ctx context.Context) (int, error) {
	subs, err := h.db.Subs.ListExpiringSoon(time.Now(), 72*time.Hour)
	if err != nil {
		return 0, err
	}
	sent := 0
	for _, s := range subs {
		vu, err := h.db.Users.Get(s.VpnUserID)
		if err != nil || vu.TelegramID == nil {
			_ = h.db.Subs.MarkExpiryNotified(s.ID, time.Now())
			continue
		}
		days := int(time.Until(s.ExpiresAt).Hours() / 24)
		if days < 1 {
			days = 1
		}
		msg := fmt.Sprintf("⚠️ Подписка истекает %s — это через %d дн.\nЧтобы не потерять доступ, продлите заранее.",
			s.ExpiresAt.Format("02.01.2006"), days)
		kb := map[string]any{"inline_keyboard": [][]map[string]string{
			{{"text": "Продлить", "callback_data": "renew"}},
		}}
		if err := h.bot.SendMessage(ctx, *vu.TelegramID, msg, kb); err != nil {
			h.log.Warn("expiry notify failed", "sub", s.ID, "err", err)
			continue // повторим на следующем тике
		}
		if err := h.db.Subs.MarkExpiryNotified(s.ID, time.Now()); err != nil {
			h.log.Warn("mark expiry notified", "sub", s.ID, "err", err)
		}
		sent++
	}
	return sent, nil
}

// NotifyAutopayFailed — автосписание не прошло: юзеру и админу.
func (h *Handlers) NotifyAutopayFailed(vpnUserID, subID int64, cause error) {
	if vu, err := h.db.Users.Get(vpnUserID); err == nil && vu.TelegramID != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		msg := "⚠️ Не удалось автоматически продлить подписку: " + cause.Error() +
			"\nПродлите вручную через «Моя подписка», иначе она скоро закончится."
		h.SendMessageE(ctx, *vu.TelegramID, msg, nil)
	}
	if h.adminChat != 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		h.SendMessageE(ctx, h.adminChat, fmt.Sprintf("⚠️ Автосписание не прошло: подписка #%d, юзер %d: %v", subID, vpnUserID, cause), nil)
	}
}

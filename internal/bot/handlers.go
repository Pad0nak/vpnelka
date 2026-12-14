package bot

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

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
}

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
		h.sendTariffMenu(ctx, chatID, vu.ID)
	case text == "/my":
		h.sendMySubs(ctx, chatID, vu.ID)
	default:
		h.SendMessageE(ctx, chatID, "Команды: /start — купить VPN, /my — мои подписки", nil)
	}
}

// HandleUpdateForTest — прямой вызов обработчика (мимо polling-цикла).
func (h *Handlers) HandleUpdateForTest(ctx context.Context, u Update) { h.handle(ctx, u) }

func (h *Handlers) sendTariffMenu(ctx context.Context, chatID, vpnUserID int64) {
	tariffs, err := h.db.Tariffs.List(true)
	if err != nil || len(tariffs) == 0 {
		h.SendMessageE(ctx, chatID, "Тарифы временно недоступны, зайдите позже", nil)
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
	h.SendMessageE(ctx, chatID, "Выберите тариф:", kb)
}

func (h *Handlers) sendMySubs(ctx context.Context, chatID, vpnUserID int64) {
	subs, err := h.db.Subs.ListActive()
	if err != nil {
		h.SendMessageE(ctx, chatID, "Ошибка, попробуйте позже", nil)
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
		fmt.Fprintf(&b, "• Подписка #%d — осталось %d дн. (до %s)\n", s.ID, days, s.ExpiresAt.Format("02.01.2006"))
	}
	b.WriteString("\nПродление: /start → выбор тарифа")
	h.SendMessageE(ctx, chatID, b.String(), nil)
}

func (h *Handlers) handleCallback(ctx context.Context, u Update) {
	cb := u.CallbackQuery
	_ = h.bot.AnswerCallback(ctx, cb.ID, "")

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
func (h *Handlers) NotifyFulfilled(vpnUserID, subID int64, _ int) {
	vu, err := h.db.Users.Get(vpnUserID)
	if err != nil || vu.TelegramID == nil {
		return // юзер без telegram — молча
	}
	msg := h.SubMessage(subID)
	if msg == "" {
		return
	}
	for attempt := 0; attempt < 3; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := h.bot.SendMessage(ctx, *vu.TelegramID, msg, nil)
		cancel()
		if err == nil {
			return
		}
		h.log.Warn("telegram send failed", "chat", *vu.TelegramID, "attempt", attempt+1, "err", err)
		time.Sleep(time.Duration(attempt+1) * 2 * time.Second) // 2s, 4s
	}
	h.log.Error("notify user failed after retries", "user", vpnUserID, "sub", subID)
}

// SubMessage — текст с подписочной ссылкой для юзера; "" если нечего выдать.
func (h *Handlers) SubMessage(subID int64) string {
	s, err := h.db.Subs.Get(subID)
	if err != nil {
		return ""
	}
	inb, err := h.db.Inbounds.Get(s.InboundID)
	if err != nil {
		return ""
	}
	node, err := h.db.Nodes.Get(inb.NodeID)
	if err != nil || node.Host == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "✅ VPN активен до %s!\n\n", s.ExpiresAt.Format("02.01.2006"))
	b.WriteString("Импортируйте в приложение (Happ, v2rayNG):\n\n")
	fmt.Fprintf(&b, "vless://%s@%s:%d?security=none&encryption=none#%s\n\n",
		s.UUID, node.Host, inb.Port, node.Name)
	fmt.Fprintf(&b, "Или URL подписки: %s/s/%s", h.publicURL, s.UUID)
	return b.String()
}

// rub — копейки → строка рублей.
func rub(kop int64) string {
	return fmt.Sprintf("%d.%02d", kop/100, kop%100)
}

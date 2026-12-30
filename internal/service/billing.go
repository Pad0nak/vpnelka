package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
	"github.com/pad0nak/vpnelka/internal/yookassa"
)

// Billing — приём платежей и превращение их в подписки.
type Billing struct {
	db  *store.DB
	vpn *VpnManager
	log *slog.Logger

	// OnFulfilled вызывается после успешной выдачи подписки
	// (для уведомления пользователя, напр. из бота). nil — без уведомления.
	OnFulfilled func(vpnUserID, subID int64, grantedDays int)
	// OnGrantFailed вызывается, если заказ оплачен, но подписка не выдана
	// (застрявший платёж). nil — только лог.
	OnGrantFailed func(orderID, vpnUserID int64, cause error)
	// Pay — создание списания сохранённым методом (nil — автопродление выключено).
	// Возвращает ID платежа в провайдере.
	Pay func(ctx context.Context, idempotenceKey string, amountKop int64, description, paymentMethodID string) (string, error)
	// OnAutopayFailed — автосписание не удалось (юзеру/админу).
	OnAutopayFailed func(vpnUserID, subID int64, cause error)
	// savePaymentFn — необязательная подмена сохранения платежа (тесты).
	savePaymentFn func(orderID int64, provider, providerID string) (int64, error)
}

func NewBilling(db *store.DB, vpn *VpnManager, log *slog.Logger) *Billing {
	return &Billing{db: db, vpn: vpn, log: log}
}

// CreateOrder создаёт заказ по тарифу и возвращает его ID.
// Цена фиксируется на момент заказа (тариф может поменяться позже).
func (b *Billing) CreateOrder(vpnUserID, tariffID int64) (int64, error) {
	t, err := b.db.Tariffs.Get(tariffID)
	if err != nil {
		return 0, fmt.Errorf("tariff %d: %w", tariffID, err)
	}
	if !t.Active {
		return 0, fmt.Errorf("tariff %d inactive", tariffID)
	}
	return b.db.Orders.Create(vpnUserID, tariffID, t.PriceKop)
}

// ConfirmPayment проводит платёж к успеху и активирует подписку.
// Идемпотентно И повторяемо: если платёж уже succeeded, но заказ не доведён
// до выданной подписки, проводка продолжается (а не no-op).
//
// Порядок гарантий:
//  1. payments.status pending→succeeded (атомарно, winner забирает подтверждение)
//  2. winner или повторный вызов: orders pending→paid (атомарно)
//  3. claim granted 0→granting (атомарно) → выдача подписки → granted=1
func (b *Billing) ConfirmPayment(ctx context.Context, paymentID int64, at time.Time) error {
	payments := b.db.Payments
	p, err := payments.Get(paymentID)
	if err != nil {
		return fmt.Errorf("payment %d: %w", paymentID, err)
	}

	first, err := payments.MarkSucceeded(p.ID, at)
	if err != nil {
		return err
	}
	if !first {
		// платёж уже подтверждён: проводка могла не дойти до выдачи — дотягиваем
		return b.finishOrder(ctx, p.OrderID)
	}

	// Мы — winner подтверждения: проводим заказ и выдаём подписку.
	o, err := b.db.Orders.Get(p.OrderID)
	if err != nil {
		// платёж без заказа — аномалия, но платёж уже succeeded
		b.log.Error("payment has no order", "payment", p.ID, "order", p.OrderID, "err", err)
		return err
	}
	won, err := b.db.Orders.MarkPaid(o.ID, at)
	if err != nil {
		return err
	}
	if !won {
		// заказ уже оплачен другим платежом — это дубль, ничего не делаем
		b.log.Warn("order already paid, duplicate payment?", "order", o.ID, "payment", p.ID)
		return nil
	}
	return b.finishOrder(ctx, o.ID)
}

// finishOrder — выдача подписки по оплаченному заказу, повторяемая.
// Атомарный claim granted 0→granting исключает двойное продление при
// параллельных вызовах (повторный webhook, reconcile). Ошибка выдачи
// откатывает claim — заказ останется «paid, не выдан» для reconcile.
func (b *Billing) finishOrder(ctx context.Context, orderID int64) error {
	o, err := b.db.Orders.Get(orderID)
	if err != nil {
		return err
	}
	switch o.Status {
	case store.OrderPending:
		// платёж succeeded, заказ ещё не проведён (сбой после MarkSucceeded)
		won, err := b.db.Orders.MarkPaid(orderID, time.Now())
		if err != nil {
			return err
		}
		if !won {
			return nil   // конкурент уже проводит
		}
	case store.OrderPaid:
		// ок: выдаём/доигрываем выдачу
	default:
		return nil   // failed/canceled — выдача не предполагается
	}
	// claim: свободный (granted=0) или застрявший (granted=-1 старше 10 минут
	// — процесс умер между claim и выдачей). Свежий чужой claim не трогаем.
	won, err := b.db.Orders.ClaimGrant(orderID, time.Now().Add(-10*time.Minute))
	if err != nil {
		return err
	}
	if !won {
		return nil   // выдача уже идёт или завершена
	}
	if err := b.grantTariff(ctx, o.VpnUserID, o.TariffID); err != nil {
		_ = b.db.Orders.ReleaseGrant(orderID)
		b.log.Error("order paid but grant failed", "order", orderID, "err", err)
		if b.OnGrantFailed != nil {
			go b.OnGrantFailed(orderID, o.VpnUserID, err)
		}
		return err
	}
	if err := b.db.Orders.MarkGranted(orderID); err != nil {
		return err
	}
	b.log.Info("order fulfilled", "order", orderID, "user", o.VpnUserID, "tariff", o.TariffID)
	if b.OnFulfilled != nil {
		if t, terr := b.db.Tariffs.Get(o.TariffID); terr == nil {
			// активная подписка юзера по всем инбаундам (без перебора):
			// продление может попасть не на первый inbound списка
			if s, serr := b.db.Subs.GetActiveByUser(o.VpnUserID); serr == nil {
				go b.OnFulfilled(o.VpnUserID, s.ID, t.Days)
			}
		}
	}
	return nil
}

// Reconcile — периодическая сверка биллинга: доводит до конца заказы,
// застрявшие из-за временных сбоев между внешним списанием и локальной записью.
func (b *Billing) Reconcile(ctx context.Context) error {
	// 1) autopay-заказы: списание у провайдера есть (provider_payment_id),
	// локальной записи платежа нет — заводим и подтверждаем
	stuck, err := b.db.Orders.ListStuckAutopay()
	if err != nil {
		return err
	}
	for _, o := range stuck {
		if _, err := b.savePaymentRetried(o.ID, "yookassa", o.ProviderPaymentID); err != nil {
			b.log.Error("reconcile: save payment", "order", o.ID, "err", err)
			continue
		}
		if err := b.ConfirmByProvider(ctx, "yookassa", o.ProviderPaymentID, time.Now()); err != nil {
			b.log.Warn("reconcile: confirm", "order", o.ID, "err", err)
			continue
		}
		b.log.Info("reconcile: stuck autopay order finished", "order", o.ID)
	}
	// 2) оплаченные заказы без выданной подписки — повторяем выдачу
	ungranted, err := b.db.Orders.ListUngranted(0, time.Now())
	if err != nil {
		return err
	}
	for _, o := range ungranted {
		if err := b.finishOrder(ctx, o.ID); err != nil {
			b.log.Warn("reconcile: grant retry failed", "order", o.ID, "err", err)
		}
	}
	return nil
}

// ConfirmByProvider — удобный вход для webhook'ов: платёж ищется по (provider, provider_id).
// Возвращает ErrNotFound, если платёж не заводили (чужой или преждевременный webhook).
func (b *Billing) ConfirmByProvider(ctx context.Context, provider, providerID string, at time.Time) error {
	p, err := b.db.Payments.GetByProvider(provider, providerID)
	if err != nil {
		return err
	}
	return b.ConfirmPayment(ctx, p.ID, at)
}

// grantTariff выдаёт товар по тарифу. Если у юзера уже есть подписка (на любом
// инбаунде) — продлеваем ИМЕННО её на её инбаунде: иначе ссылка и конфиг клиента
// молча сменятся, а исходная подписка продолжит истекать. Наименее загруженный
// inbound выбирается только для первой подписки юзера.
func (b *Billing) grantTariff(ctx context.Context, vpnUserID, tariffID int64) error {
	t, err := b.db.Tariffs.Get(tariffID)
	if err != nil {
		return err
	}
	if s, serr := b.db.Subs.GetLatestByUser(vpnUserID); serr == nil {
		return b.vpn.ExtendOrCreate(ctx, vpnUserID, s.InboundID, t.Days)
	} else if serr != store.ErrNotFound {
		return serr
	}
	inb, err := b.vpn.PickInbound()
	if err != nil {
		return err
	}
	return b.vpn.ExtendOrCreate(ctx, vpnUserID, inb.ID, t.Days)
}

// savePaymentRetried сохраняет локальную запись платежа, повторяя при сбое БД:
// после успешного внешнего списания потерять запись нельзя — по (provider,
// provider_id) webhook ищет платёж для подтверждения.
func (b *Billing) savePaymentRetried(orderID int64, provider, providerID string) (int64, error) {
	if b.savePaymentFn != nil {
		return b.savePaymentFn(orderID, provider, providerID)
	}
	var lastErr error
	for i := 0; i < 3; i++ {
		id, err := b.db.Payments.Create(orderID, provider, providerID)
		if err == nil {
			return id, nil
		}
		lastErr = err
		time.Sleep(time.Duration(i+1) * 500 * time.Millisecond)
	}
	return 0, lastErr
}

// CancelByProvider закрывает локальный платёж и заказ при подтверждённой
// отмене провайдером (идемпотентно: pending→canceled, повтор — ErrNotFound не даёт).
func (b *Billing) CancelByProvider(ctx context.Context, provider, providerID string) error {
	p, err := b.db.Payments.GetByProvider(provider, providerID)
	if err != nil {
		return err
	}
	if err := b.db.Payments.SetStatus(p.ID, store.PayCanceled); err != nil {
		return err
	}
	// заказ закрываем, только если он ещё pending (не оплачен другим платежом)
	if o, oerr := b.db.Orders.Get(p.OrderID); oerr == nil && o.Status == store.OrderPending {
		_ = b.db.Orders.SetStatus(o.ID, store.OrderCanceled)
	}
	return nil
}

// AutopayDue проводит автосписания за подписки, истекающие в пределах within.
// Успешное списание продлевает подписку. Ошибки делятся на подтверждённый
// отказ (4xx) и неизвестный результат (сеть/5xx/429): при неизвестном
// результате попытка и pending-заказ сохраняются, следующий тик повторяет
// Pay с тем же idempotency key (order-<id>) — ЮKassa вернёт тот же платёж.
// Возвращает число успешных списаний.
func (b *Billing) AutopayDue(ctx context.Context, within time.Duration) (int, error) {
	if b.Pay == nil {
		return 0, nil
	}
	subs, err := b.db.Subs.ListAutopayDue(time.Now(), within)
	if err != nil {
		return 0, err
	}
	done := 0
	for _, s := range subs {
		vu, err := b.db.Users.Get(s.VpnUserID)
		if err != nil || vu.PaymentMethodID == "" {
			continue
		}
		// тариф берём из последнего оплаченного заказа юзера
		o, err := b.db.Orders.LastPaidByUser(s.VpnUserID)
		if err != nil {
			b.log.Warn("autopay: no paid order to base renewal on", "sub", s.ID, "err", err)
			_ = b.db.Subs.MarkAutopayAttempt(s.ID, time.Now())
			continue
		}
		t, err := b.db.Tariffs.Get(o.TariffID)
		if err != nil {
			continue
		}
		// возобновляемая попытка: если у юзера уже есть pending autopay-заказ
		// (неизвестный результат прошлого тика), повторяем ЕГО — attempt уже
		// стоит, claim не нужен; ключ идемпотентности тот же, новое списание
		// не создастся
		var orderID int64
		jo, jerr := b.db.Orders.LastPendingAutopay(s.VpnUserID)
			switch {
		case jerr == nil:
			orderID = jo.ID
			if jo.ProviderPaymentID != "" {
				// списание уже прошло: локальной записи нет — заводим и подтверждаем
				if err := b.finishChargedOrder(ctx, orderID, jo.ProviderPaymentID); err != nil {
					b.log.Warn("autopay: resume charged order", "order", orderID, "err", err)
					continue
				}
				done++
				continue
			}
		case errors.Is(jerr, store.ErrNotFound):
			// атомарный claim: подписку берёт только один воркер — двойного
			// списания при параллельных запусках не будет
			won, cerr := b.db.Subs.ClaimAutopay(s.ID, time.Now())
			if cerr != nil || !won {
				continue
			}
			orderID, err = b.db.Orders.CreateAutopay(s.VpnUserID, o.TariffID, t.PriceKop)
			if err != nil {
				b.log.Warn("autopay: create order", "sub", s.ID, "err", err)
				// снимаем attempt, иначе подписка никогда не попадёт в ListAutopayDue
				_ = b.db.Subs.ClearAutopayAttempt(s.ID)
				continue
			}
		default:
			continue
		}
		payID, err := b.Pay(ctx, fmt.Sprintf("order-%d", orderID), t.PriceKop,
			fmt.Sprintf("VPNelka — автопродление заказа #%d", orderID), vu.PaymentMethodID)
		if err != nil {
			if payDefinitive(err) {
				b.log.Warn("autopay: charge refused", "sub", s.ID, "err", err)
				_ = b.db.Subs.ClearAutopayAttempt(s.ID)
				_ = b.db.Orders.SetStatus(orderID, store.OrderFailed)
				if b.OnAutopayFailed != nil {
					go b.OnAutopayFailed(s.VpnUserID, s.ID, err)
				}
			} else {
				// неизвестный результат (сеть/таймаут/5xx): attempt и pending-заказ
				// остаются — следующий тик повторит Pay с тем же ключом идемпотентности
				b.log.Warn("autopay: charge result unknown, will resume", "sub", s.ID, "order", orderID, "err", err)
			}
			continue
		}
		// деньги списаны: durably запоминаем ID платежа провайдера на заказе —
		// даже при полном сбое локальной записи reconcile его восстановит
		if err := b.db.Orders.SetProviderPayment(orderID, payID); err != nil {
			b.log.Error("autopay: remember provider payment", "order", orderID, "payment", payID, "err", err)
		}
		if err := b.finishChargedOrder(ctx, orderID, payID); err != nil {
			b.log.Warn("autopay: finish charged order", "order", orderID, "payment", payID, "err", err)
			continue
		}
		b.log.Info("autopay charged", "sub", s.ID, "order", orderID, "amount", t.PriceKop)
		done++
	}
	return done, nil
}

// finishChargedOrder — заводит локальную запись платежа (с ретраями) и
// подтверждает заказ. Ошибки не критичны: reconcile добьёт по
// provider_payment_id.
func (b *Billing) finishChargedOrder(ctx context.Context, orderID int64, providerPayID string) error {
	internalPayID, err := b.savePaymentRetried(orderID, "yookassa", providerPayID)
	if err != nil {
		// списание есть, локальной записи нет: reconcile восстановит по
		// provider_payment_id, записанному на заказе
		b.log.Error("autopay: save payment failed after charge", "order", orderID, "payment", providerPayID, "err", err)
		return err
	}
	// автосписание проходит сразу (capture=true); статус всё равно перепроверяем
	if err := b.ConfirmPayment(ctx, internalPayID, time.Now()); err != nil {
		// деньги списаны: попытку НЕ снимаем (защита от повторного списания),
		// webhook от ЮKassa или reconcile доведёт проводку
		b.log.Warn("autopay: confirm failed", "order", orderID, "payment", providerPayID, "err", err)
		return err
	}
	return nil
}

// payDefinitive — подтверждённый ли отказ провайдера: только клиентские 4xx.
// Транспортные ошибки и 5xx/429 означают НЕИЗВЕСТНЫЙ результат (списание
// могло пройти).
func payDefinitive(err error) bool {
	var he *yookassa.HTTPError
	if errors.As(err, &he) {
		return he.Status >= 400 && he.Status < 500 && he.Status != 429
	}
	return false   // transport error / 5xx / 429 / неизвестная ошибка
}

// SaveUserPaymentMethod запоминает сохранённый способ оплаты из платежа.
func (b *Billing) SaveUserPaymentMethod(ctx context.Context, fetch func(context.Context, string) (string, string, error), paymentID string) {
	p, err := b.db.Payments.GetByProvider("yookassa", paymentID)
	if err != nil {
		return
	}
	id, title, err := fetch(ctx, paymentID)
	if err != nil || id == "" {
		return
	}
	o, err := b.db.Orders.Get(p.OrderID)
	if err != nil {
		return
	}
	if err := b.db.Users.SetPaymentMethod(o.VpnUserID, id, title); err != nil {
		b.log.Warn("save payment method", "user", o.VpnUserID, "err", err)
		return
	}
	b.log.Info("payment method saved for autopay", "user", o.VpnUserID)
}

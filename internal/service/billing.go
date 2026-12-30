package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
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
// Идемпотентно: повторный вызов для того же платежа ничего не меняет.
//
// Порядок гарантий:
//  1. payments.status pending→succeeded (атомарно, winner забирает подтверждение)
//  2. winner: orders pending→paid (атомарно)
//  3. winner: активация/продление подписки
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
		b.log.Info("payment already confirmed", "payment", p.ID)
		return nil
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

	if err := b.grantTariff(ctx, o.VpnUserID, o.TariffID); err != nil {
		// Заказ оплачен, но подписка не выдана — чинится ручным reconcile.
		b.log.Error("order paid but grant failed", "order", o.ID, "err", err)
		if b.OnGrantFailed != nil {
			go b.OnGrantFailed(o.ID, o.VpnUserID, err)
		}
		return err
	}
	b.log.Info("order fulfilled", "order", o.ID, "user", o.VpnUserID, "tariff", o.TariffID)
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
// Успешное списание продлевает подписку; неуспех снимает отметку попытки,
// чтобы повторить на следующем тике, и уведомляет.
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
		// атомарный claim: подписку берёт только один воркер — двойного
		// списания при параллельных запусках не будет
		won, err := b.db.Subs.ClaimAutopay(s.ID, time.Now())
		if err != nil || !won {
			continue
		}
		orderID, err := b.db.Orders.Create(s.VpnUserID, o.TariffID, t.PriceKop)
		if err != nil {
			b.log.Warn("autopay: create order", "sub", s.ID, "err", err)
			// снимаем attempt, иначе подписка никогда не попадёт в ListAutopayDue
			_ = b.db.Subs.ClearAutopayAttempt(s.ID)
			continue
		}
		payID, err := b.Pay(ctx, fmt.Sprintf("order-%d", orderID), t.PriceKop,
			fmt.Sprintf("VPNelka — автопродление заказа #%d", orderID), vu.PaymentMethodID)
		if err != nil {
			b.log.Warn("autopay: charge failed", "sub", s.ID, "err", err)
			_ = b.db.Subs.ClearAutopayAttempt(s.ID)
			_ = b.db.Orders.SetStatus(orderID, store.OrderFailed)
			if b.OnAutopayFailed != nil {
				go b.OnAutopayFailed(s.VpnUserID, s.ID, err)
			}
			continue
		}
		// деньги уже списаны у провайдера — локальную запись платёж сохраняем
		// обязательно: повторяем при сбое БД, иначе webhook не найдёт платёж
		var internalPayID int64
		if internalPayID, err = b.savePaymentRetried(orderID, "yookassa", payID); err != nil {
			// списание есть, локальной записи нет: attempt остаётся (без повторного
			// списания), заказ pending — сводится webhook'ом от ЮKassa
			b.log.Error("autopay: save payment failed after charge", "order", orderID, "payment", payID, "err", err)
			continue
		}
		// автосписание проходит сразу (capture=true); статус всё равно перепроверяем
		if err := b.ConfirmPayment(ctx, internalPayID, time.Now()); err != nil {
			// деньги списаны: попытку НЕ снимаем (защита от повторного списания),
			// webhook от ЮKassa или reconcile доведёт проводку
			b.log.Warn("autopay: confirm failed", "sub", s.ID, "payment", payID, "err", err)
			continue
		}
		b.log.Info("autopay charged", "sub", s.ID, "order", orderID, "amount", t.PriceKop)
		done++
	}
	return done, nil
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

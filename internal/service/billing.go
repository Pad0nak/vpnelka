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
			// ищем свежую активную подписку юзера, чтобы сообщить её ID
			if inb, gerr := b.db.Inbounds.ListAll(); gerr == nil && len(inb) > 0 {
				if s, serr := b.db.Subs.GetActiveByUserInbound(o.VpnUserID, inb[0].ID); serr == nil {
					go b.OnFulfilled(o.VpnUserID, s.ID, t.Days)
				}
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

// grantTariff выдаёт товар по тарифу: активирует существующую подписку пользователя
// на инбаунде по умолчанию или создаёт новую.
// Пока инбаунд один на инсталляцию — берём первый попавшийся.
// TODO(M3): выбор инбаунда по нагрузке/региону.
func (b *Billing) grantTariff(ctx context.Context, vpnUserID, tariffID int64) error {
	t, err := b.db.Tariffs.Get(tariffID)
	if err != nil {
		return err
	}
	inbounds, err := b.db.Inbounds.ListAll()
	if err != nil {
		return err
	}
	if len(inbounds) == 0 {
		return fmt.Errorf("no inbounds configured")
	}
	return b.vpn.ExtendOrCreate(ctx, vpnUserID, inbounds[0].ID, t.Days)
}

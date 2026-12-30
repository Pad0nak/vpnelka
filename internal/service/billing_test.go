package service

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
	"github.com/pad0nak/vpnelka/internal/yookassa"
)

func setupBilling(t *testing.T) (*Billing, *VpnManager, *fakeNode) {
	t.Helper()
	db, err := store.OpenDB(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	if _, err := db.Nodes.Create(&store.Node{Name: "n1", APIAddr: "fake:1", Host: "vpn.example.ru"}); err != nil {
		t.Fatalf("node: %v", err)
	}
	if _, err := db.Inbounds.Create(&store.Inbound{NodeID: 1, Tag: "vless-in", Port: 443, Protocol: "vless"}); err != nil {
		t.Fatalf("inbound: %v", err)
	}
	if _, err := db.Tariffs.Create(&store.Tariff{Name: "1 мес", Days: 30, PriceKop: 20000, Active: true}); err != nil {
		t.Fatalf("tariff: %v", err)
	}

	fn := &fakeNode{users: map[string]string{}, traffic: map[string]int64{}}
	m := NewVpnManager(db, testLogger())
	m.dialer = func(string) (NodeAPI, error) { return fn, nil }
	return NewBilling(db, m, testLogger()), m, fn
}

func TestBillingFullCycle(t *testing.T) {
	b, m, fn := setupBilling(t)
	ctx := context.Background()

	userID, err := b.db.Users.Create(&store.VpnUser{Note: "buyer"})
	if err != nil {
		t.Fatalf("user: %v", err)
	}

	// заказ + платёж
	orderID, err := b.CreateOrder(userID, 1)
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	payID, err := b.db.Payments.Create(orderID, "yookassa", "pay-1")
	if err != nil {
		t.Fatalf("create payment: %v", err)
	}
	_ = payID

	// confirm через provider-id (путь webhook'а)
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err != nil {
		t.Fatalf("confirm: %v", err)
	}

	// подписка создана и раскатана
	subs, err := b.db.Subs.GetActiveByUserInbound(userID, 1)
	if err != nil {
		t.Fatalf("subscription must exist: %v", err)
	}
	if len(fn.users) != 1 {
		t.Fatalf("user must be on node: %v", fn.users)
	}
	email := "sub-" + itoa(subs.ID) + "@vpnelka"
	if _, ok := fn.users[email]; !ok {
		t.Fatalf("wrong email: %v", fn.users)
	}
	if subs.ExpiresAt.Before(time.Now().Add(29 * 24 * time.Hour)) {
		t.Fatalf("expiry too early: %v", subs.ExpiresAt)
	}

	// идемпотентность: повторный confirm ничего не ломает
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err != nil {
		t.Fatalf("re-confirm: %v", err)
	}
	if len(fn.users) != 1 {
		t.Fatalf("duplicate push after re-confirm: %v", fn.users)
	}
	_ = m

	// второй заказ того же тарифа = продление той же подписки
	order2, err := b.CreateOrder(userID, 1)
	if err != nil {
		t.Fatalf("order2: %v", err)
	}
	pay2, _ := b.db.Payments.Create(order2, "yookassa", "pay-2")
	_ = pay2
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-2", time.Now()); err != nil {
		t.Fatalf("confirm2: %v", err)
	}
	subs2, _ := b.db.Subs.GetActiveByUserInbound(userID, 1)
	if subs2.ID != subs.ID {
		t.Fatal("must extend the same subscription, not create another")
	}
	if !subs2.ExpiresAt.After(subs.ExpiresAt.Add(29 * 24 * time.Hour)) {
		t.Fatalf("expiry must extend ~30d: %v -> %v", subs.ExpiresAt, subs2.ExpiresAt)
	}
}

func TestBillingInactiveTariff(t *testing.T) {
	b, _, _ := setupBilling(t)
	if err := b.db.Tariffs.SetActive(1, false); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "x"})
	if _, err := b.CreateOrder(userID, 1); err == nil {
		t.Fatal("expected error for inactive tariff")
	}
}

func TestBillingUnknownWebhook(t *testing.T) {
	b, _, _ := setupBilling(t)
	err := b.ConfirmByProvider(context.Background(), "yookassa", "ghost", time.Now())
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func TestAutopayDueChargesAndExtends(t *testing.T) {
	b, _, _ := setupBilling(t)
	ctx := context.Background()

	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "auto"})
	b.db.Users.SetPaymentMethod(userID, "pm-1", "Visa ••4444")
	orderID, _ := b.CreateOrder(userID, 1)
	b.db.Payments.Create(orderID, "yookassa", "pay-1")
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	sub, _ := b.db.Subs.GetActiveByUserInbound(userID, 1)
	// подписка истекает через 12 часов — попадает в окно 24ч
	b.db.Exec(`UPDATE subscriptions SET expires_at=? WHERE id=?`, time.Now().Add(12*time.Hour).UTC().Format(time.RFC3339), sub.ID)

	var charged int
	b.Pay = func(_ context.Context, key string, kop int64, desc, method string) (string, error) {
		charged++
		if method != "pm-1" || kop != 20000 {
			t.Errorf("charge %d %s", kop, method)
		}
		return "pay-auto-" + key, nil
	}

	// первое списание
	n, err := b.AutopayDue(ctx, 24*time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("first run: n=%d err=%v", n, err)
	}
	// подписка продлена на полный срок
	sub2, _ := b.db.Subs.Get(sub.ID)
	if sub2.ExpiresAt.Before(time.Now().Add(29 * 24 * time.Hour)) {
		t.Fatalf("must be extended: %v", sub2.ExpiresAt)
	}
	// отметка попытки снята после продления
	if a := autopayAttempt(t, b, sub.ID); a {
		t.Fatal("attempt must be cleared after extension")
	}
	// повторный тик в том же окне: срок уже далёк → списаний нет
	if n, _ = b.AutopayDue(ctx, 24*time.Hour); n != 0 || charged != 1 {
		t.Fatalf("second run must be no-op: n=%d charged=%d", n, charged)
	}

	// заказ подтверждён: создан новый оплаченный заказ
	orders, _ := b.db.Orders.List()
	if len(orders) != 2 {
		t.Fatalf("must have 2 orders, got %d", len(orders))
	}
}

func TestAutopaySkipsNoMethodAndFailedCharge(t *testing.T) {
	b, m, _ := setupBilling(t)
	ctx := context.Background()

	// юзер без method: пропускается, отметка не ставится
	u1, _ := b.db.Users.Create(&store.VpnUser{Note: "no-method"})
	_, err := m.Activate(ctx, u1, 1, 30, nil)
	if err != nil {
		t.Fatal(err)
	}
	sub1, _ := b.db.Subs.GetActiveByUserInbound(u1, 1)
	b.db.Exec(`UPDATE subscriptions SET expires_at=? WHERE id=?`, time.Now().Add(12*time.Hour).UTC().Format(time.RFC3339), sub1.ID)

	// юзер с method и оплаченным заказом (база для автосписания), но списание падает
	u2, _ := b.db.Users.Create(&store.VpnUser{Note: "fail-charge"})
	b.db.Users.SetPaymentMethod(u2, "pm-2", "MC ••2211")
	o2, _ := b.CreateOrder(u2, 1)
	b.db.Payments.Create(o2, "yookassa", "pay-u2")
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-u2", time.Now()); err != nil {
		t.Fatal(err)
	}
	sub2, _ := b.db.Subs.GetActiveByUserInbound(u2, 1)
	b.db.Exec(`UPDATE subscriptions SET expires_at=? WHERE id=?`, time.Now().Add(12*time.Hour).UTC().Format(time.RFC3339), sub2.ID)

	var failed atomic.Int64
	b.OnAutopayFailed = func(vpnUserID, subID int64, cause error) { failed.Add(1) }
	b.Pay = func(_ context.Context, key string, kop int64, desc, method string) (string, error) {
		return "", &yookassa.HTTPError{Method: "POST", Path: "/payments", Status: 400, Body: "insufficient funds"}
	}

	n, err := b.AutopayDue(ctx, 24*time.Hour)
	if err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	// уведомление асинхронное
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && failed.Load() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if failed.Load() != 1 {
		t.Fatalf("OnAutopayFailed must fire once, got %d", failed.Load())
	}
	// у упавшей попытка снята → следующий тик повторит
	if a := autopayAttempt(t, b, sub2.ID); a {
		t.Fatal("failed charge must clear attempt")
	}
	// подписки остались активны
	for _, s := range []int64{sub1.ID, sub2.ID} {
		sx, _ := b.db.Subs.Get(s)
		if !sx.Active {
			t.Fatalf("sub %d must stay active", s)
		}
	}
}

// autopayAttempt — стоит ли отметка попытки автосписания у подписки.
func autopayAttempt(t *testing.T, b *Billing, subID int64) bool {
	t.Helper()
	var ap sql.NullString
	if err := b.db.QueryRow(`SELECT autopay_attempt_at FROM subscriptions WHERE id=?`, subID).Scan(&ap); err != nil {
		t.Fatal(err)
	}
	return ap.Valid
}

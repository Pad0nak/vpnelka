package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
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

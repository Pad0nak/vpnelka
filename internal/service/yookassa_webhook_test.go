package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
	"github.com/pad0nak/vpnelka/internal/yookassa"
)

// TestWebhookFullFlow — фейковая ЮKassa → webhook → подписка на ноде.
func TestWebhookFullFlow(t *testing.T) {
	db, err := store.OpenDB(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	_, _ = db.Nodes.Create(&store.Node{Name: "n1", APIAddr: "fake:1", Host: "vpn.example.ru"})
	if _, err := db.Inbounds.Create(&store.Inbound{NodeID: 1, Tag: "vless-in", Port: 443, Protocol: "vless"}); err != nil {
		t.Fatalf("inbound: %v", err)
	}
	if _, err := db.Tariffs.Create(&store.Tariff{Name: "1 мес", Days: 30, PriceKop: 20000, Active: true}); err != nil {
		t.Fatalf("tariff: %v", err)
	}
	userID, _ := db.Users.Create(&store.VpnUser{Note: "buyer"})

	fn := &fakeNode{users: map[string]string{}, traffic: map[string]int64{}}
	vpnMgr := NewVpnManager(db, testLogger())
	vpnMgr.dialer = func(string) (NodeAPI, error) { return fn, nil }
	bill := NewBilling(db, vpnMgr, testLogger())

	// Фейковая ЮKassa: статус платежа — succeeded (проверка через API).
	yk := yookassa.New("shop", "secret")
	ysrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"id":"pay-777","status":"succeeded"}`))
	}))
	defer ysrv.Close()
	yk.SetBase(ysrv.URL)

	h := NewYooKassaWebhook(yk, bill, testLogger())

	// Заказ + платёж заранее созданы (как при покупке через бота).
	orderID, err := bill.CreateOrder(userID, 1)
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	if _, err := db.Payments.Create(orderID, "yookassa", "pay-777"); err != nil {
		t.Fatalf("payment: %v", err)
	}

	// Webhook: только succeeded перепроверяется и подтверждается.
	notify := func(event string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]any{
			"event":  event,
			"object": map[string]any{"id": "pay-777", "status": "succeeded"},
		})
		req := httptest.NewRequest(http.MethodPost, "/api/yookassa/notify", bytes.NewReader(b))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := notify("payment.waiting_for_capture"); rec.Code != 200 {
		t.Fatalf("waiting event: %d", rec.Code)
	}
	if _, err := db.Subs.GetActiveByUserInbound(userID, 1); err != store.ErrNotFound {
		t.Fatalf("sub must not exist yet, got %v", err)
	}

	if rec := notify("payment.succeeded"); rec.Code != 200 {
		t.Fatalf("succeeded event: %d %s", rec.Code, rec.Body.String())
	}
	subs, err := db.Subs.GetActiveByUserInbound(userID, 1)
	if err != nil {
		t.Fatalf("sub must exist: %v", err)
	}
	if len(fn.users) != 1 {
		t.Fatalf("user must be on node: %v", fn.users)
	}
	_ = subs

	// Повторная доставка (ат-least-once) — идемпотентно.
	if rec := notify("payment.succeeded"); rec.Code != 200 {
		t.Fatalf("replay: %d", rec.Code)
	}
	if len(fn.users) != 1 {
		t.Fatalf("duplicate push: %v", fn.users)
	}

	// Неизвестный платёж — 200, тихо.
	b, _ := json.Marshal(map[string]any{"event": "payment.succeeded", "object": map[string]any{"id": "ghost"}})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("ghost webhook: %d", rec.Code)
	}

	_ = context.Background
	_ = time.Now
}

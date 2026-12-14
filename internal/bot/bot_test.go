package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pad0nak/vpnelka/internal/service"
	"github.com/pad0nak/vpnelka/internal/store"
	"github.com/pad0nak/vpnelka/internal/yookassa"
)

func testLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(discardW{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

// fakeNode — фейковая нода (дублирует минимальный набор из service-тестов).
type fakeNode struct {
	users map[string]string
}

func (f *fakeNode) AddVLESSUser(_ context.Context, tag, email, uuid, flow string) error {
	f.users[email] = uuid
	return nil
}

func (f *fakeNode) RemoveVLESSUser(_ context.Context, tag, email string) error {
	delete(f.users, email)
	return nil
}

func (f *fakeNode) UserTraffic(_ context.Context, email string) (int64, error) {
	return 0, nil
}

func (f *fakeNode) Close() error { return nil }

type discardW struct{}

func (discardW) Write(p []byte) (int, error) { return len(p), nil }

// fakeTG — фейковый Telegram Bot API: собирает вызовы, отдаёт updates по требованию.
type fakeTG struct {
	mu      sync.Mutex
	sent    []map[string]any // sendMessage
	updates []map[string]any // заготовленные updates
}

func newFakeTG(t *testing.T) (*fakeTG, *Bot) {
	ft := &fakeTG{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method := strings.TrimPrefix(r.URL.Path, "/botTOKEN/")
		ft.mu.Lock()
		defer ft.mu.Unlock()
		switch method {
		case "getMe":
			w.Write([]byte(`{"ok":true,"result":{"username":"vpnelka_bot"}}`))
		case "getUpdates":
			var result []map[string]any
			if len(ft.updates) > 0 {
				result = append(result, ft.updates[0])
				ft.updates = ft.updates[1:]
			}
			out, _ := json.Marshal(map[string]any{"ok": true, "result": result})
			w.Write(out)
		case "sendMessage":
			ft.sent = append(ft.sent, body)
			w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
		case "answerCallbackQuery":
			w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			w.Write([]byte(`{"ok":true,"result":{}}`))
		}
	}))
	t.Cleanup(srv.Close)
	b := New("TOKEN", testLog())
	b.SetBase(srv.URL + "/botTOKEN")
	return ft, b
}

func setupBotWorld(t *testing.T) (*fakeTG, *Handlers) {
	db, err := store.OpenDB(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Nodes.Create(&store.Node{Name: "n1", APIAddr: "fake:1", Host: "vpn.example.ru"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Inbounds.Create(&store.Inbound{NodeID: 1, Tag: "vless-in", Port: 443, Protocol: "vless"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Tariffs.Create(&store.Tariff{Name: "1 мес", Days: 30, PriceKop: 20000, Active: true}); err != nil {
		t.Fatal(err)
	}

	// фейковая нода для VpnManager
	fn := &fakeNode{users: map[string]string{}}
	vpnMgr := service.NewVpnManager(db, testLog())
	vpnMgr.SetDialer(func(string) (service.NodeAPI, error) { return fn, nil })
	bill := service.NewBilling(db, vpnMgr, testLog())

	// фейковая ЮKassa: статус всегда succeeded
	yk := yookassa.New("shop", "sec")
	ysrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.Write([]byte(`{"id":"yk-1","status":"pending","confirmation":{"type":"redirect","confirmation_url":"https://yoo/pay/1"}}`))
			return
		}
		w.Write([]byte(`{"id":"yk-1","status":"succeeded"}`))
	}))
	t.Cleanup(ysrv.Close)
	yk.SetBase(ysrv.URL)

	ft, b := newFakeTG(t)
	h := NewHandlers(db, bill, b, testLog(), yk, "https://vpnelka.example")
	return ft, h
}

func msgUpdate(text string) map[string]any {
	return map[string]any{
		"update_id": 1,
		"message": map[string]any{
			"chat": map[string]any{"id": 100},
			"text": text,
			"from": map[string]any{"id": 555, "username": "user1", "first_name": "U"},
		},
	}
}

func TestBotFlow(t *testing.T) {
	ft, h := setupBotWorld(t)

	// /start → меню тарифов (напрямую через обработчик)
	ft.mu.Lock()
	ft.updates = append(ft.updates, msgUpdate("/start"))
	ft.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var upd Update
	b0, _ := json.Marshal(msgUpdate("/start"))
	_ = json.Unmarshal(b0, &upd)
	upd.UpdateID = 1
	h.HandleUpdateForTest(ctx, upd)

	waitFor(t, time.Second, func() bool {
		ft.mu.Lock()
		defer ft.mu.Unlock()
		return len(ft.sent) > 0
	})
	ft.mu.Lock()
	text1, _ := ft.sent[0]["text"].(string)
	ft.mu.Unlock()
	if !strings.Contains(text1, "Привет") {
		t.Fatalf("first message must greet: %q", text1)
	}
	// второе сообщение — меню тарифов
	ft.mu.Lock()
	text2, _ := ft.sent[1]["text"].(string)
	ft.mu.Unlock()
	if !strings.Contains(text2, "Выберите тариф") {
		t.Fatalf("second message must be tariff menu: %q", text2)
	}

	// пользователь нажал тариф (callback buy:1:1)
	var cbUpd Update
	b1, _ := json.Marshal(map[string]any{
		"update_id": 2,
		"callback_query": map[string]any{
			"id":   "cb1",
			"from": map[string]any{"id": 100},
			"data": "buy:1:1",
		},
	})
	_ = json.Unmarshal(b1, &cbUpd)
	h.HandleUpdateForTest(ctx, cbUpd)

	waitFor(t, time.Second, func() bool {
		ft.mu.Lock()
		defer ft.mu.Unlock()
		return len(ft.sent) > 2
	})
	ft.mu.Lock()
	payText, _ := ft.sent[2]["text"].(string)
	ft.mu.Unlock()
	if !strings.Contains(payText, "https://yoo/pay/1") {
		t.Fatalf("payment link: %q", payText)
	}
	cancel()
}

func waitFor(t *testing.T, d time.Duration, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timeout")
}

var _ = fmt.Sprintf
var _ = os.Getenv

func TestExpiryReminderAndRenewButton(t *testing.T) {
	ft, h := setupBotWorld(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// юзер + подписка, истекающая через 2 дня
	vuID, err := h.db.Users.Create(&store.VpnUser{TelegramID: ptrInt64(555), Note: "@user1"})
	if err != nil {
		t.Fatal(err)
	}
	subID, err := h.db.Subs.Create(&store.Subscription{
		VpnUserID: vuID, InboundID: 1, UUID: "u-1", Active: true,
		ExpiresAt: time.Now().Add(48 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	n, err := h.RefillDue(ctx)
	if err != nil || n != 1 {
		t.Fatalf("refill due: n=%d err=%v", n, err)
	}
	ft.mu.Lock()
	if len(ft.sent) != 1 {
		ft.mu.Unlock()
		t.Fatalf("want 1 reminder, got %d", len(ft.sent))
	}
	text, _ := ft.sent[0]["text"].(string)
	ft.mu.Unlock()
	if !strings.Contains(text, "истекает") {
		t.Fatalf("reminder text: %q", text)
	}

	// повторный проход — без дублей
	if n, _ := h.RefillDue(ctx); n != 0 {
		t.Fatalf("second pass must not repeat: %d", n)
	}
	s, _ := h.db.Subs.Get(subID)
	if s == nil {
		t.Fatal("sub must exist")
	}

	// кнопка «Продлить» (callback renew) → меню тарифов
	var cu Update
	if err := json.Unmarshal([]byte(`{"update_id":2,"callback_query":{"id":"cb1","from":{"id":555},"data":"renew"}}`), &cu); err != nil {
		t.Fatal(err)
	}
	h.HandleUpdateForTest(ctx, cu)
	ft.mu.Lock()
	defer ft.mu.Unlock()
	last := ft.sent[len(ft.sent)-1]
	if txt, _ := last["text"].(string); !strings.Contains(txt, "Выберите тариф") {
		t.Fatalf("renew must open tariff menu, got %q", txt)
	}
}

func ptrInt64(v int64) *int64 { return &v }

package api

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
)

func TestSubPage(t *testing.T) {
	db, err := store.OpenDB(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	if _, err := db.Nodes.Create(&store.Node{Name: "msk-1", APIAddr: "127.0.0.1:10085", Host: "vpn1.example.ru"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Inbounds.Create(&store.Inbound{NodeID: 1, Tag: "vless-in", Port: 443, Protocol: "vless"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Users.Create(&store.VpnUser{Note: "u"}); err != nil {
		t.Fatal(err)
	}
	subID, err := db.Subs.Create(&store.Subscription{
		VpnUserID: 1, InboundID: 1, UUID: "aaaa-bbbb",
		Active: true, ExpiresAt: time.Now().Add(24 * time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = subID

	sp := NewSubPage(db, "https://vpn.example.ru")
	mux := http.NewServeMux()
	sp.Register(mux)

	// клиент (v2ray-приложение): base64-подписка
	req := httptest.NewRequest(http.MethodGet, "/s/aaaa-bbbb", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("client: %d", rec.Code)
	}
	body := rec.Body.String()
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("ct: %s", got)
	}
	if want := "vless://aaaa-bbbb@vpn1.example.ru:443?encryption=none&type=tcp&security=none#msk-1%20%E2%80%94%20VPNelka"; !containsDecoded(body, want) {
		t.Fatalf("body: %q", body)
	}

	// браузер: HTML со ссылкой
	req2 := httptest.NewRequest(http.MethodGet, "/s/aaaa-bbbb", nil)
	req2.Header.Set("Accept", "text/html,application/xhtml+xml")
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != 200 || rec2.Body.String() == body {
		t.Fatalf("html: %d %q", rec2.Code, rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), "https://vpn.example.ru/s/aaaa-bbbb") {
		t.Fatalf("html must contain absolute sub URL: %q", rec2.Body.String())
	}

	// неактивная подписка → 410 с русским текстом
	if _, err := db.Subs.Create(&store.Subscription{
		VpnUserID: 1, InboundID: 1, UUID: "dead",
		Active: false, ExpiresAt: time.Now().Add(24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	req3 := httptest.NewRequest(http.MethodGet, "/s/dead", nil)
	req3.Header.Set("Accept", "text/html")
	rec3 := httptest.NewRecorder()
	mux.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusGone || !strings.Contains(rec3.Body.String(), "Продлите") {
		t.Fatalf("inactive: %d %q", rec3.Code, rec3.Body.String())
	}

	// неизвестный uuid → 404
	req4 := httptest.NewRequest(http.MethodGet, "/s/nope", nil)
	req4.Header.Set("Accept", "text/html")
	rec4 := httptest.NewRecorder()
	mux.ServeHTTP(rec4, req4)
	if rec4.Code != 404 || !strings.Contains(rec4.Body.String(), "не найдена") {
		t.Fatalf("unknown: %d %q", rec4.Code, rec4.Body.String())
	}
}

func containsDecoded(b64, want string) bool {
	dec, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return false
	}
	return string(dec) == want
}

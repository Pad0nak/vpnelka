package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pad0nak/vpnelka/internal/service"
	"github.com/pad0nak/vpnelka/internal/store"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func setupAPI(t *testing.T) *httptest.Server {
	t.Helper()
	db, err := store.OpenDB(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	vpnMgr := service.NewVpnManager(db, testLogger())
	bill := service.NewBilling(db, vpnMgr, testLogger())
	mux := http.NewServeMux()
	a := New(db, bill, vpnMgr, "secret-tok")
	a.Register(mux)
	a.RegisterAdmin(mux)
	NewSubPage(db, "").Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func req(t *testing.T, c *http.Client, method, url, tok string, body any) (int, []byte) {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	r, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatalf("req: %v", err)
	}
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.Do(r)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes()
}

func TestAdminAPI(t *testing.T) {
	srv := setupAPI(t)
	c := srv.Client()
	const tok = "secret-tok"

	// без токена — 401
	if code, _ := req(t, c, http.MethodGet, srv.URL+"/api/tariffs", "", nil); code != 401 {
		t.Fatalf("no auth: %d", code)
	}

	// тариф
	code, body := req(t, c, http.MethodPost, srv.URL+"/api/tariffs", tok, store.Tariff{Name: "1 мес", Days: 30, PriceKop: 20000, Active: true})
	if code != 201 {
		t.Fatalf("tariff create: %d %s", code, body)
	}
	var idr map[string]int64
	_ = json.Unmarshal(body, &idr)

	// список тарифов
	code, body = req(t, c, http.MethodGet, srv.URL+"/api/tariffs", tok, nil)
	if code != 200 || !bytes.Contains(body, []byte("1 мес")) {
		t.Fatalf("tariff list: %d %s", code, body)
	}

	// деактивация
	code, _ = req(t, c, http.MethodPatch, srv.URL+"/api/tariffs/"+itoa(idr["id"]), tok, map[string]bool{"active": false})
	if code != 204 {
		t.Fatalf("tariff patch: %d", code)
	}

	// нода + инбаунд
	code, body = req(t, c, http.MethodPost, srv.URL+"/api/nodes", tok, store.Node{Name: "n1", APIAddr: "127.0.0.1:10085"})
	if code != 201 {
		t.Fatalf("node create: %d", code)
	}
	_ = json.Unmarshal(body, &idr)
	code, _ = req(t, c, http.MethodPost, srv.URL+"/api/inbounds", tok, store.Inbound{NodeID: idr["id"], Tag: "vless-in", Port: 443, Protocol: "vless"})
	if code != 201 {
		t.Fatalf("inbound create: %d", code)
	}

	// заказ по деактивированному тарифу → 400
	code, _ = req(t, c, http.MethodPost, srv.URL+"/api/orders", tok, map[string]int64{"vpn_user_id": 1, "tariff_id": 1})
	if code != 400 {
		t.Fatalf("order on inactive tariff must be 400, got %d", code)
	}

	// активируем тариф обратно — он снова в списке активных
	code, _ = req(t, c, http.MethodPatch, srv.URL+"/api/tariffs/1", tok, map[string]bool{"active": true})
	if code != 204 {
		t.Fatalf("tariff re-patch: %d", code)
	}

	// юзер с id=1 не существует (эндпоинт создания юзеров — M3, бот) — FOREIGN KEY → 400
	code, _ = req(t, c, http.MethodPost, srv.URL+"/api/orders", tok, map[string]int64{"vpn_user_id": 1, "tariff_id": 1})
	if code != 400 {
		t.Fatalf("order for missing user must be 400, got %d", code)
	}

	// подтверждение несуществующего заказа → 404
	if code, _ = req(t, c, http.MethodPost, srv.URL+"/api/orders/999/confirm", tok, nil); code != 404 {
		t.Fatalf("confirm missing order: %d", code)
	}

	// 404 на несуществующий заказ
	if code, _ := req(t, c, http.MethodGet, srv.URL+"/api/orders/999", tok, nil); code != 404 {
		t.Fatalf("missing order: %d", code)
	}
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func TestAdminUI(t *testing.T) {
	srv := setupAPI(t)
	c := srv.Client()
	const tok = "secret-tok"

	// Логин с неверным токеном → форма с ошибкой
	resp, err := c.PostForm(srv.URL+"/admin/login", url.Values{"token": {"wrong"}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "Неверный токен") {
		t.Fatal("wrong-token login must show error")
	}

	// Логин с правильным токеном → редирект, cookie установлена
	jar, _ := cookiejar.New(nil)
	c2 := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // не следуем — проверяем редирект сами
	}}
	resp, err = c2.PostForm(srv.URL+"/admin/login", url.Values{"token": {tok}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login: %d", resp.StatusCode)
	}

	// Страница админки отдаёт контент
	resp, err = c2.Get(srv.URL + "/admin")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "VPNelka") {
		t.Fatalf("admin page must render, got: %.200s", body)
	}

	// Создание тарифа формой → появился в API
	resp, err = c2.PostForm(srv.URL+"/admin/tariffs", url.Values{"name": {"UI-тариф"}, "days": {"7"}, "price": {"99.50"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	code, body := req(t, c, http.MethodGet, srv.URL+"/api/tariffs", tok, nil)
	if code != 200 || !strings.Contains(string(body), "UI-тариф") {
		t.Fatalf("tariff from UI form must be created: %d %s", code, body)
	}
}

func TestAdminGrantAndStopAndRevenue(t *testing.T) {
	srv := setupAPI(t)
	c := srv.Client()
	const tok = "secret-tok"

	// тариф + нода с host + инбаунд
	if code, _ := req(t, c, http.MethodPost, srv.URL+"/api/tariffs", tok,
		store.Tariff{Name: "t", Days: 30, PriceKop: 15000, Active: true}); code != 201 {
		t.Fatal("tariff")
	}
	if code, _ := req(t, c, http.MethodPost, srv.URL+"/api/nodes", tok,
		store.Node{Name: "n1", APIAddr: "127.0.0.1:10085", Host: "vpn.example.ru"}); code != 201 {
		t.Fatal("node")
	}
	if code, _ := req(t, c, http.MethodPost, srv.URL+"/api/inbounds", tok,
		store.Inbound{NodeID: 1, Tag: "vless-in", Port: 443, Protocol: "vless"}); code != 201 {
		t.Fatal("inbound")
	}

	jar, _ := cookiejar.New(nil)
	c2 := &http.Client{Jar: jar}
	if _, err := c2.PostForm(srv.URL+"/admin/login", url.Values{"token": {tok}}); err != nil {
		t.Fatal(err)
	}

	// выдача вручную
	resp, err := c2.PostForm(srv.URL+"/admin/grant",
		url.Values{"note": {"Иван"}, "inbound_id": {"1"}, "days": {"30"}, "limit_gb": {"10"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Request.URL.Query().Get("tab"); got != "subs" {
		t.Fatalf("grant must land on subs tab, got %q", resp.Request.URL)
	}
	code, body := req(t, c, http.MethodGet, srv.URL+"/api/subscriptions", tok, nil)
	if code != 200 || !strings.Contains(string(body), `"traffic_limit_bytes":10737418240`) {
		t.Fatalf("sub with 10GB limit expected, got %d %s", code, body)
	}

	// нода создаётся и удаляется формой
	resp, err = c2.PostForm(srv.URL+"/admin/nodes",
		url.Values{"name": {"n2"}, "api_addr": {"127.0.0.1:10086"}, "host": {"vpn2.example.ru"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Request.URL.Query().Get("tab"); got != "nodes" {
		t.Fatalf("node create must land on nodes tab, got %q", resp.Request.URL)
	}
	resp, err = c2.PostForm(srv.URL+"/admin/nodes/2/delete", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if code, body := req(t, c, http.MethodGet, srv.URL+"/api/nodes", tok, nil); code != 200 || strings.Contains(string(body), "vpn2.example.ru") {
		t.Fatalf("node must be deleted: %s", body)
	}

	// продление существующего юзера той же формой: срок вырастает, новых юзеров нет
	code, before := req(t, c, http.MethodGet, srv.URL+"/api/subscriptions", tok, nil)
	if code != 200 {
		t.Fatal("list")
	}
	var subsBefore []store.Subscription
	_ = json.Unmarshal(before, &subsBefore)
	resp, err = c2.PostForm(srv.URL+"/admin/grant",
		url.Values{"user_id": {"1"}, "inbound_id": {"1"}, "days": {"30"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	code, after := req(t, c, http.MethodGet, srv.URL+"/api/subscriptions", tok, nil)
	var subsAfter []store.Subscription
	_ = json.Unmarshal(after, &subsAfter)
	if code != 200 || len(subsAfter) != len(subsBefore) {
		t.Fatalf("extension must not create subs: %d", len(subsAfter))
	}
	if !subsAfter[0].ExpiresAt.After(subsBefore[0].ExpiresAt.Add(20 * 24 * time.Hour)) {
		t.Fatalf("expiry must grow: %v -> %v", subsBefore[0].ExpiresAt, subsAfter[0].ExpiresAt)
	}

	// стоп подписки
	resp, err = c2.PostForm(srv.URL+"/admin/subscriptions/1/stop", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Request.URL.Query().Get("tab"); got != "subs" {
		t.Fatalf("stop must land on subs tab, got %q", resp.Request.URL)
	}
	code, body = req(t, c, http.MethodGet, srv.URL+"/api/subscriptions", tok, nil)
	if code != 200 || strings.Contains(string(body), `"active":true`) {
		t.Fatalf("sub must be stopped, got %d %s", code, body)
	}
}

func TestAdminUsersTabAndQR(t *testing.T) {
	srv := setupAPI(t)
	c := srv.Client()
	jar, _ := cookiejar.New(nil)
	c2 := &http.Client{Jar: jar}
	if _, err := c2.PostForm(srv.URL+"/admin/login", url.Values{"token": {"secret-tok"}}); err != nil {
		t.Fatal(err)
	}
	// вкладка юзеров рендерится с заметкой
	resp3, err := c2.Get(srv.URL + "/admin?tab=users")
	if err != nil {
		t.Fatal(err)
	}
	body3, _ := io.ReadAll(resp3.Body)
	resp3.Body.Close()
	if resp3.StatusCode != 200 || !strings.Contains(string(body3), "Юзеры") {
		t.Fatalf("users tab: %d", resp3.StatusCode)
	}
	// QR-эндпоинт: несуществующий uuid → 404
	if code, _ := req(t, c, http.MethodGet, srv.URL+"/s/no-such-uuid/qr", "", nil); code != http.StatusNotFound {
		t.Fatalf("qr missing uuid: %d", code)
	}
	// активная подписка → PNG
	node := store.Node{Name: "n", APIAddr: "127.0.0.1:1", Host: "vpn.example.ru"}
	if code, _ := req(t, c, http.MethodPost, srv.URL+"/api/nodes", "secret-tok", node); code != 201 {
		t.Fatal("node")
	}
	if code, _ := req(t, c, http.MethodPost, srv.URL+"/api/inbounds", "secret-tok",
		store.Inbound{NodeID: 1, Tag: "vless-in", Port: 443, Protocol: "vless"}); code != 201 {
		t.Fatal("inbound")
	}
	// юзер + подписка через ручную выдачу
	resp2, err := c2.PostForm(srv.URL+"/admin/grant",
		url.Values{"note": {"qr-user"}, "inbound_id": {"1"}, "days": {"30"}})
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	code, body := req(t, c, http.MethodGet, srv.URL+"/api/subscriptions", "secret-tok", nil)
	if code != 200 || len(body) == 0 {
		t.Fatal("no subs")
	}
	var subs []store.Subscription
	_ = json.Unmarshal(body, &subs)
	if len(subs) == 0 {
		t.Fatal("grant must create a sub")
	}
	resp, err := c.Get(srv.URL + "/s/" + subs[0].UUID + "/qr")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("qr: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

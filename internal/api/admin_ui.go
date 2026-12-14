package api

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
)

// Веб-админка: минимальный UI продавца на stdlib-шаблонах.
// Все мутирующие действия — POST-формы с bearer-токеном в cookie.

const adminCookie = "vpnelka_admin"

var adminTmpl = template.Must(template.New("admin").Funcs(adminFuncs).Parse(`<!DOCTYPE html>
<html lang="ru"><head><meta charset="utf-8"><title>VPNelka — админка</title>
<style>
body{font-family:sans-serif;max-width:1000px;margin:2rem auto;padding:0 1rem;color:#222}
table{border-collapse:collapse;width:100%;margin:.5rem 0 1.5rem}
th,td{border:1px solid #ccc;padding:.35rem .6rem;text-align:left;font-size:.9rem}
th{background:#f4f4f4}
h2{margin-top:2rem}
form.inline{display:inline}
input,button{font-size:.9rem;padding:.25rem .45rem}
button{cursor:pointer}
.ok{color:#080;font-size:.9rem}.bad{color:#c00;font-size:.9rem}
nav a{margin-right:1rem}
</style></head><body>
<h1>VPNelka</h1>
<p>{{if .Token}}<span class="ok">Авторизован</span> · <form class="inline" method="post" action="/admin/logout"><button>Выйти</button></form>{{else}}<span class="bad">Не авторизован</span>{{end}}</p>
{{range .Flash}}<p class="ok">{{.}}</p>{{end}}{{range .Errs}}<p class="bad">{{.}}</p>{{end}}
{{if .Token}}
{{if ne .RevenueTotal 0}}<p>Выручка: <b>{{printf "%.2f" (divf .RevenueTotal 100)}} ₽</b> за всё время · {{printf "%.2f" (divf .RevenueMonth 100)}} ₽ за 30 дней</p>{{end}}
<nav><a href="/admin">Тарифы</a><a href="/admin?tab=orders">Заказы</a><a href="/admin?tab=subs">Подписки</a><a href="/admin?tab=users">Юзеры</a><a href="/admin?tab=nodes">Ноды</a><a href="/admin?tab=inbounds">Инбаунды</a></nav>
{{if eq .Tab "orders"}}<h2>Заказы</h2>
<table><tr><th>ID</th><th>Юзер</th><th>Тариф</th><th>Сумма</th><th>Статус</th><th>Создан</th><th></th></tr>
{{range .Orders}}<tr><td>{{.ID}}</td><td>{{.VpnUserID}}</td><td>{{.TariffID}}</td><td>{{printf "%.2f" (divf .AmountKop 100)}} ₽</td>
<td>{{.Status}}</td><td>{{.CreatedAt.Format "02.01 15:04"}}</td>
<td>{{if eq .Status "pending"}}<form class="inline" method="post" action="/admin/orders/{{.ID}}/confirm"><button>Подтвердить оплату</button></form>{{end}}</td></tr>{{end}}</table>{{end}}
{{if eq .Tab "subs"}}<h2>Подписки</h2>
<table><tr><th>ID</th><th>Юзер</th><th>Инбаунд</th><th>UUID</th><th>Ссылка</th><th>Активна</th><th>До</th><th>Трафик</th><th></th></tr>
{{range .Subs}}<tr><td>{{.ID}}</td><td>{{.VpnUserID}}</td><td>{{.InboundID}}</td><td style="font-size:.75rem">{{.UUID}}</td><td><a href="/s/{{.UUID}}" target="_blank">ссылка</a></td>
<td>{{if .Active}}✅{{else}}❌{{end}}</td><td>{{.ExpiresAt.Format "02.01.2006"}}</td><td>{{traffic .TrafficUsed}}</td>
<td>{{if .Active}}<form class="inline" method="post" action="/admin/subscriptions/{{.ID}}/stop"><button>Стоп</button></form>{{end}}</td></tr>{{end}}</table>
<h3>Выдать подписку вручную</h3>
<form method="post" action="/admin/grant">
<input name="user_id" type="number" placeholder="ID юзера (пусто=новый)" size="10">
<input name="note" placeholder="Имя/заметка (для нового юзера)">
<select name="inbound_id">{{range .Inbounds}}<option value="{{.ID}}">инбаунд {{.ID}} — {{.Tag}} ({{.Security}})</option>{{end}}</select>
<input name="days" type="number" placeholder="Дней" required size="6">
<input name="limit_gb" type="number" step="0.1" placeholder="Лимит ГБ (пусто=∞)" size="12">
<button>Выдать</button></form>{{end}}
{{if eq .Tab "users"}}<h2>Юзеры</h2>
<table><tr><th>ID</th><th>Telegram</th><th>Заметка</th><th>Карта</th><th>Автоплатёж</th></tr>
{{range .Users}}<tr><td>{{.ID}}</td><td>{{if .TelegramID}}{{.TelegramID}}{{else}}—{{end}}</td><td>{{.Note}}</td>
<td>{{if .PaymentTitle}}{{.PaymentTitle}}{{else}}—{{end}}</td>
<td>{{if .PaymentMethodID}}{{if .Autopay}}вкл{{else}}выкл{{end}}{{else}}—{{end}}</td></tr>{{end}}</table>{{end}}
{{if eq .Tab "nodes"}}<h2>Ноды</h2>
<table><tr><th>ID</th><th>Имя</th><th>API</th><th>Хост</th><th>Заметка</th><th></th></tr>
{{range .Nodes}}<tr><td>{{.ID}}</td><td>{{.Name}}</td><td>{{.APIAddr}}</td><td>{{.Host}}</td><td>{{.Remark}}</td>
<td><form class="inline" method="post" action="/admin/nodes/{{.ID}}/delete"><button>Удалить</button></form></td></tr>{{end}}</table>
<h3>Новая нода</h3>
<form method="post" action="/admin/nodes">
<input name="name" placeholder="Имя (msk-1)" required>
<input name="api_addr" placeholder="gRPC API 127.0.0.1:10085" required>
<input name="host" placeholder="Публичный адрес для клиентов" required>
<input name="remark" placeholder="Заметка">
<button>Создать</button></form>
{{end}}
{{if eq .Tab "inbounds"}}<h2>Инбаунды</h2>
<table><tr><th>ID</th><th>Нода</th><th>Тег</th><th>Порт</th><th>Транспорт</th><th>Транспортные параметры</th></tr>
{{range .Inbounds}}<tr><td>{{.ID}}</td><td>{{.NodeID}}</td><td>{{.Tag}}</td><td>{{.Port}}</td>
<td>{{.Network}} / {{.Security}}</td>
<td style="font-size:.75rem">sni={{.SNI}} fp={{.Fingerprint}} pbk={{.PublicKey}} sid={{.ShortID}} flow={{.Flow}}</td></tr>{{end}}</table>
<h3>Новый инбаунд</h3>
<form method="post" action="/admin/inbounds">
<input name="node_id" type="number" placeholder="ID ноды" required size="6">
<input name="tag" placeholder="Тег в Xray (vless-in)" required>
<input name="port" type="number" placeholder="Порт" required size="6">
<select name="security"><option value="none">none</option><option value="tls">tls</option><option value="reality" selected>reality</option></select>
<input name="sni" placeholder="SNI (маскировка)">
<input name="fingerprint" placeholder="fp (chrome)" value="chrome" size="8">
<input name="public_key" placeholder="pbk (публичный ключ)" size="20">
<input name="short_id" placeholder="sid (hex)" size="6">
<input name="flow" placeholder="flow (xtls-rprx-vision)" value="xtls-rprx-vision" size="14">
<button>Создать</button></form>
<p style="font-size:.85rem">Приватный ключ reality генерируется так: <code>vpnelka -reality-gen</code> — первую строку в конфиг Xray, вторую (публичную) в поле pbk.</p>
<h2>Тарифы</h2>
<table><tr><th>ID</th><th>Название</th><th>Дней</th><th>Цена</th><th>Активен</th></tr>
{{range .Tariffs}}<tr><td>{{.ID}}</td><td>{{.Name}}</td><td>{{.Days}}</td><td>{{printf "%.2f" (divf .PriceKop 100)}} ₽</td><td>{{if .Active}}✅{{else}}❌{{end}}</td></tr>{{end}}</table>
<h3>Новый тариф</h3>
<form method="post" action="/admin/tariffs">
<input name="name" placeholder="Название" required> <input name="days" type="number" placeholder="Дней" required size="5">
<input name="price" type="number" step="0.01" placeholder="Цена, ₽" required size="7"> <button>Создать</button></form>{{end}}
{{else}}
<form method="post" action="/admin/login">
<input type="password" name="token" placeholder="Админ-токен" required> <button>Войти</button></form>
{{end}}
</body></html>`))

var adminFuncs = template.FuncMap{
	"divf": func(a int64, b int64) float64 { return float64(a) / float64(b) },
	"traffic": func(b int64) string {
		const mb = 1 << 20
		const gb = 1 << 30
		switch {
		case b >= gb:
			return fmt.Sprintf("%.2f ГБ", float64(b)/gb)
		case b >= mb:
			return fmt.Sprintf("%.1f МБ", float64(b)/mb)
		default:
			return fmt.Sprintf("%d Б", b)
		}
	},
}

type adminData struct {
	Token        bool
	RevenueTotal int64
	RevenueMonth int64
	Tab      string
	Flash    []string
	Errs     []string
	Orders   []store.Order
	Subs     []store.Subscription
	Nodes    []store.Node
	Inbounds []store.Inbound
	Tariffs  []store.Tariff
	Users    []store.VpnUser
}

func (a *API) RegisterAdmin(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin", a.adminPage)
	mux.HandleFunc("POST /admin/login", a.adminLogin)
	mux.HandleFunc("POST /admin/logout", a.adminLogout)
	mux.HandleFunc("POST /admin/orders/{id}/confirm", a.adminConfirm)
	mux.HandleFunc("POST /admin/tariffs", a.adminCreateTariff)
	mux.HandleFunc("POST /admin/inbounds", a.adminCreateInbound)
	mux.HandleFunc("POST /admin/subscriptions/{id}/stop", a.adminStopSub)
	mux.HandleFunc("POST /admin/grant", a.adminGrant)
	mux.HandleFunc("POST /admin/nodes", a.adminCreateNode)
	mux.HandleFunc("POST /admin/nodes/{id}/delete", a.adminDeleteNode)
}

func (a *API) adminToken(r *http.Request) string {
	if c, err := r.Cookie(adminCookie); err == nil {
		return c.Value
	}
	return ""
}

func (a *API) adminLogin(w http.ResponseWriter, r *http.Request) {
	tok := r.FormValue("token")
	if tok != a.adminTok {
		http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: "", MaxAge: -1, Path: "/"})
		a.renderAdmin(w, "", "", []string{}, []string{"Неверный токен"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: adminCookie, Value: tok, Path: "/",
		MaxAge: int(12 * time.Hour / time.Second), HttpOnly: true,
	})
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (a *API) adminLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: adminCookie, Value: "", MaxAge: -1, Path: "/"})
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (a *API) adminPage(w http.ResponseWriter, r *http.Request) {
	tok := a.adminToken(r)
	if tok == "" || (a.adminTok != "" && tok != a.adminTok) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		adminTmpl.Execute(w, adminData{Tab: ""}) // Token=false → форма логина
		return
	}
	tab := r.URL.Query().Get("tab")
	switch tab {
	case "", "orders", "subs", "nodes", "inbounds", "users":
	default:
		tab = ""
	}
	a.renderAdmin(w, tok, tab, nil, nil)
}

func (a *API) renderAdmin(w http.ResponseWriter, tok, tab string, flash, errs []string) {
	d := adminData{Token: tok != "", Tab: tab, Flash: flash, Errs: errs}
	if total, month, err := a.db.Orders.Revenue(time.Now().AddDate(0, 0, -30)); err == nil {
		d.RevenueTotal, d.RevenueMonth = total, month
	}
	if orders, err := a.db.Orders.List(); err == nil {
		d.Orders = orders
	}
	if subs, err := a.db.Subs.List(); err == nil {
		d.Subs = subs
	}
	if nodes, err := a.db.Nodes.List(); err == nil {
		d.Nodes = nodes
	}
	if inbs, err := a.db.Inbounds.ListAll(); err == nil {
		d.Inbounds = inbs
	}
	if tariffs, err := a.db.Tariffs.List(false); err == nil {
		d.Tariffs = tariffs
	}
	if users, err := a.db.Users.List(); err == nil {
		d.Users = users
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	adminTmpl.Execute(w, d)
}

// adminConfirm — подтверждение заказа кнопкой из веб-админки.
func (a *API) adminConfirm(w http.ResponseWriter, r *http.Request) {
	if !a.adminSession(r, w) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	o, err := a.db.Orders.Get(id)
	if err != nil {
		http.Error(w, "order not found", http.StatusNotFound)
		return
	}
	payID, err := a.db.Payments.Create(o.ID, "manual", fmt.Sprintf("manual-%d", o.ID))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := a.bill.ConfirmPayment(ctx, payID, time.Now()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin?tab=orders", http.StatusSeeOther)
}

// adminCreateTariff — создание тарифа формой из веб-админки.
func (a *API) adminCreateTariff(w http.ResponseWriter, r *http.Request) {
	if !a.adminSession(r, w) {
		return
	}
	name := r.FormValue("name")
	days, err1 := strconv.Atoi(r.FormValue("days"))
	price, err2 := strconv.ParseFloat(r.FormValue("price"), 64)
	if name == "" || err1 != nil || err2 != nil || days <= 0 || price < 0 {
		http.Error(w, "bad form values", http.StatusBadRequest)
		return
	}
	if _, err := a.db.Tariffs.Create(&store.Tariff{
		Name: name, Days: days, PriceKop: int64(price * 100), Active: true,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin?tab=nodes", http.StatusSeeOther)
}

// adminCreateInbound — создание инбаунда с параметрами транспорта.
func (a *API) adminCreateInbound(w http.ResponseWriter, r *http.Request) {
	if !a.adminSession(r, w) {
		return
	}
	nodeID, err1 := strconv.ParseInt(r.FormValue("node_id"), 10, 64)
	port, err2 := strconv.Atoi(r.FormValue("port"))
	tag := r.FormValue("tag")
	if tag == "" || err1 != nil || err2 != nil || port <= 0 {
		http.Error(w, "bad form values", http.StatusBadRequest)
		return
	}
	in := &store.Inbound{
		NodeID: nodeID, Tag: tag, Port: port, Protocol: "vless",
		Network:     "tcp",
		Security:    r.FormValue("security"),
		SNI:         r.FormValue("sni"),
		Fingerprint: r.FormValue("fingerprint"),
		PublicKey:   r.FormValue("public_key"),
		ShortID:     r.FormValue("short_id"),
		Flow:        r.FormValue("flow"),
	}
	if in.Security == store.SecReality && (in.PublicKey == "" || in.SNI == "") {
		http.Error(w, "для reality нужны pbk и sni", http.StatusBadRequest)
		return
	}
	if _, err := a.db.Inbounds.Create(in); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin?tab=inbounds", http.StatusSeeOther)
}

// adminSession — проверка cookie-токена для POST-форм админки.
func (a *API) adminSession(r *http.Request, w http.ResponseWriter) bool {
	tok := a.adminToken(r)
	if tok == "" || (a.adminTok != "" && tok != a.adminTok) {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return false
	}
	return true
}

// adminStopSub — кнопка «Стоп»: деактивировать подписку и снять юзера с ноды.
func (a *API) adminStopSub(w http.ResponseWriter, r *http.Request) {
	if !a.adminSession(r, w) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := a.vpn.Stop(ctx, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin?tab=subs", http.StatusSeeOther)
}

// adminGrant — выдать подписку вручную (без бота): юзер создаётся по заметке.
func (a *API) adminGrant(w http.ResponseWriter, r *http.Request) {
	if !a.adminSession(r, w) {
		return
	}
	note := strings.TrimSpace(r.FormValue("note"))
	inboundID, err1 := strconv.ParseInt(r.FormValue("inbound_id"), 10, 64)
	days, err2 := strconv.Atoi(r.FormValue("days"))
	if err1 != nil || err2 != nil || days <= 0 {
		http.Error(w, "bad form values", http.StatusBadRequest)
		return
	}
	// указан юзер → продлеваем ему; иначе создаём нового по заметке
	var existingID int64
	if v := r.FormValue("user_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "bad user_id", http.StatusBadRequest)
			return
		}
		existingID = id
	}
	if existingID == 0 && note == "" {
		http.Error(w, "нужна заметка или ID существующего юзера", http.StatusBadRequest)
		return
	}
	var limit *int64
	if gb := r.FormValue("limit_gb"); gb != "" {
		f, err := strconv.ParseFloat(gb, 64)
		if err != nil || f <= 0 {
			http.Error(w, "bad limit", http.StatusBadRequest)
			return
		}
		l := int64(f * (1 << 30))
		limit = &l
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if existingID != 0 {
		if err := a.vpn.ExtendOrCreate(ctx, existingID, inboundID, days); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, "/admin?tab=subs", http.StatusSeeOther)
		return
	}
	vuID, err := a.db.Users.Create(&store.VpnUser{Note: note})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := a.vpn.Activate(ctx, vuID, inboundID, days, limit); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin?tab=subs", http.StatusSeeOther)
}

// adminCreateNode — добавление ноды формой.
func (a *API) adminCreateNode(w http.ResponseWriter, r *http.Request) {
	if !a.adminSession(r, w) {
		return
	}
	n := &store.Node{
		Name:    strings.TrimSpace(r.FormValue("name")),
		APIAddr: strings.TrimSpace(r.FormValue("api_addr")),
		Host:    strings.TrimSpace(r.FormValue("host")),
		Remark:  r.FormValue("remark"),
	}
	if n.Name == "" || n.APIAddr == "" || n.Host == "" {
		http.Error(w, "имя, API и публичный адрес обязательны", http.StatusBadRequest)
		return
	}
	if _, err := a.db.Nodes.Create(n); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin?tab=nodes", http.StatusSeeOther)
}

// adminDeleteNode — удаление ноды (инбаунды уходят каскадом).
func (a *API) adminDeleteNode(w http.ResponseWriter, r *http.Request) {
	if !a.adminSession(r, w) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	if err := a.db.Nodes.Delete(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin?tab=nodes", http.StatusSeeOther)
}

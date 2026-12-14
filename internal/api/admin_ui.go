package api

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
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
<nav><a href="/admin">Тарифы</a><a href="/admin?tab=orders">Заказы</a><a href="/admin?tab=subs">Подписки</a><a href="/admin?tab=nodes">Ноды</a></nav>
{{if eq .Tab "orders"}}<h2>Заказы</h2>
<table><tr><th>ID</th><th>Юзер</th><th>Тариф</th><th>Сумма</th><th>Статус</th><th>Создан</th><th></th></tr>
{{range .Orders}}<tr><td>{{.ID}}</td><td>{{.VpnUserID}}</td><td>{{.TariffID}}</td><td>{{printf "%.2f" (divf .AmountKop 100)}} ₽</td>
<td>{{.Status}}</td><td>{{.CreatedAt.Format "02.01 15:04"}}</td>
<td>{{if eq .Status "pending"}}<form class="inline" method="post" action="/admin/orders/{{.ID}}/confirm"><button>Подтвердить оплату</button></form>{{end}}</td></tr>{{end}}</table>{{end}}
{{if eq .Tab "subs"}}<h2>Подписки</h2>
<table><tr><th>ID</th><th>Юзер</th><th>Инбаунд</th><th>UUID</th><th>Активна</th><th>До</th><th>Трафик</th></tr>
{{range .Subs}}<tr><td>{{.ID}}</td><td>{{.VpnUserID}}</td><td>{{.InboundID}}</td><td style="font-size:.75rem">{{.UUID}}</td>
<td>{{if .Active}}✅{{else}}❌{{end}}</td><td>{{.ExpiresAt.Format "02.01.2006"}}</td><td>{{traffic .TrafficUsed}}</td></tr>{{end}}</table>{{end}}
{{if eq .Tab "nodes"}}<h2>Ноды</h2>
<table><tr><th>ID</th><th>Имя</th><th>API</th><th>Хост</th><th>Заметка</th></tr>
{{range .Nodes}}<tr><td>{{.ID}}</td><td>{{.Name}}</td><td>{{.APIAddr}}</td><td>{{.Host}}</td><td>{{.Remark}}</td></tr>{{end}}</table>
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
	Token    bool
	Tab      string
	Flash    []string
	Errs     []string
	Orders   []store.Order
	Subs     []store.Subscription
	Nodes    []store.Node
	Tariffs  []store.Tariff
}

func (a *API) RegisterAdmin(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin", a.adminPage)
	mux.HandleFunc("POST /admin/login", a.adminLogin)
	mux.HandleFunc("POST /admin/logout", a.adminLogout)
	mux.HandleFunc("POST /admin/orders/{id}/confirm", a.adminConfirm)
	mux.HandleFunc("POST /admin/tariffs", a.adminCreateTariff)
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
	case "", "orders", "subs", "nodes":
	default:
		tab = ""
	}
	a.renderAdmin(w, tok, tab, nil, nil)
}

func (a *API) renderAdmin(w http.ResponseWriter, tok, tab string, flash, errs []string) {
	d := adminData{Token: tok != "", Tab: tab, Flash: flash, Errs: errs}
	if orders, err := a.db.Orders.List(); err == nil {
		d.Orders = orders
	}
	if subs, err := a.db.Subs.List(); err == nil {
		d.Subs = subs
	}
	if nodes, err := a.db.Nodes.List(); err == nil {
		d.Nodes = nodes
	}
	if tariffs, err := a.db.Tariffs.List(false); err == nil {
		d.Tariffs = tariffs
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

// adminSession — проверка cookie-токена для POST-форм админки.
func (a *API) adminSession(r *http.Request, w http.ResponseWriter) bool {
	tok := a.adminToken(r)
	if tok == "" || (a.adminTok != "" && tok != a.adminTok) {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return false
	}
	return true
}

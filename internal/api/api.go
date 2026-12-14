// Package api — HTTP API панели (админские операции).
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/pad0nak/vpnelka/internal/service"
	"github.com/pad0nak/vpnelka/internal/store"
)

// API — обработчики панели. Авторизация: Bearer-токен администратора.
type API struct {
	db       *store.DB
	bill     *service.Billing
	vpn      *service.VpnManager
	adminTok string
}

func New(db *store.DB, bill *service.Billing, vpn *service.VpnManager, adminToken string) *API {
	return &API{db: db, bill: bill, vpn: vpn, adminTok: adminToken}
}

// Register вешает маршруты на mux.
func (a *API) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/tariffs", a.auth(a.listTariffs))
	mux.Handle("POST /api/tariffs", a.auth(a.createTariff))
	mux.Handle("PATCH /api/tariffs/{id}", a.auth(a.patchTariff))
	mux.Handle("GET /api/nodes", a.auth(a.listNodes))
	mux.Handle("POST /api/nodes", a.auth(a.createNode))
	mux.Handle("POST /api/inbounds", a.auth(a.createInbound))
	mux.Handle("PATCH /api/inbounds/{id}", a.auth(a.patchInbound))
	mux.Handle("DELETE /api/inbounds/{id}", a.auth(a.deleteInbound))
	mux.Handle("GET /api/subscriptions", a.auth(a.listSubs))
	mux.Handle("PATCH /api/subscriptions/{id}/inbound", a.auth(a.moveSub))
	mux.Handle("POST /api/traffic/collect", a.auth(a.collectTraffic))
	mux.Handle("POST /api/orders", a.auth(a.createOrder))
	mux.Handle("POST /api/orders/{id}/confirm", a.auth(a.confirmOrder))
	mux.Handle("GET /api/orders/{id}", a.auth(a.getOrder))
}

func (a *API) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.adminTok != "" && r.Header.Get("Authorization") != "Bearer "+a.adminTok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, "not found", http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

func (a *API) listTariffs(w http.ResponseWriter, r *http.Request) {
	list, err := a.db.Tariffs.List(false)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *API) createTariff(w http.ResponseWriter, r *http.Request) {
	var t store.Tariff
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id, err := a.db.Tariffs.Create(&t)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (a *API) patchTariff(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	var body struct {
		Active *bool `json:"active"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Active == nil {
		http.Error(w, "need {active: bool}", http.StatusBadRequest)
		return
	}
	if err := a.db.Tariffs.SetActive(id, *body.Active); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) listNodes(w http.ResponseWriter, r *http.Request) {
	list, err := a.db.Nodes.List()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *API) createNode(w http.ResponseWriter, r *http.Request) {
	var n store.Node
	if err := json.NewDecoder(r.Body).Decode(&n); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id, err := a.db.Nodes.Create(&n)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (a *API) createInbound(w http.ResponseWriter, r *http.Request) {
	var in store.Inbound
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id, err := a.db.Inbounds.Create(&in)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// patchInbound: {"sni":"...","public_key":"...","short_id":"...","security":"...","port":N}
// — правка транспортных параметров инбаунда без пересоздания.
func (a *API) patchInbound(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	in, err := a.db.Inbounds.Get(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Security    *string `json:"security"`
		SNI         *string `json:"sni"`
		Fingerprint *string `json:"fingerprint"`
		PublicKey   *string `json:"public_key"`
		ShortID     *string `json:"short_id"`
		Flow        *string `json:"flow"`
		Port        *int    `json:"port"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	if body.Security != nil {
		in.Security = *body.Security
	}
	if body.SNI != nil {
		in.SNI = *body.SNI
	}
	if body.Fingerprint != nil {
		in.Fingerprint = *body.Fingerprint
	}
	if body.PublicKey != nil {
		in.PublicKey = *body.PublicKey
	}
	if body.ShortID != nil {
		in.ShortID = *body.ShortID
	}
	if body.Flow != nil {
		in.Flow = *body.Flow
	}
	if body.Port != nil {
		in.Port = *body.Port
	}
	if in.Security == store.SecReality && (in.PublicKey == "" || in.SNI == "") {
		http.Error(w, "для reality нужны pbk и sni", http.StatusBadRequest)
		return
	}
	if err := a.db.Inbounds.Update(in); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) deleteInbound(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	if err := a.db.Inbounds.Delete(id); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) listSubs(w http.ResponseWriter, r *http.Request) {
	list, err := a.db.Subs.ListActive()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// moveSub: {"inbound_id":2} → переносит подписку на другой инбаунд
// (снять юзера со старого, раскатать на новый).
func (a *API) moveSub(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	var body struct {
		InboundID int64 `json:"inbound_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.InboundID == 0 {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := a.vpn.MoveToInbound(ctx, id, body.InboundID); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// createOrder: {"vpn_user_id":1,"tariff_id":1} → создаёт заказ.
func (a *API) createOrder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		VpnUserID int64 `json:"vpn_user_id"`
		TariffID  int64 `json:"tariff_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id, err := a.bill.CreateOrder(body.VpnUserID, body.TariffID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// collectTraffic — немедленный сбор трафика с нод (обычно по таймеру).
func (a *API) collectTraffic(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	n, err := a.vpn.CollectTraffic(ctx)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, `{"collected":%d}`, n)
}

// confirmOrder — ручное подтверждение оплаты заказа админом
// (перевод на карту, наличные). Платёж регистрируется как provider=manual.
func (a *API) confirmOrder(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	o, err := a.db.Orders.Get(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	payID, err := a.db.Payments.Create(o.ID, "manual", fmt.Sprintf("manual-%d", o.ID))
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := a.bill.ConfirmPayment(ctx, payID, time.Now()); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) getOrder(w http.ResponseWriter, r *http.Request) {	id, err := pathID(r)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	o, err := a.db.Orders.Get(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

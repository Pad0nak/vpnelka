package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
	"github.com/pad0nak/vpnelka/internal/yookassa"
)

// YooKassaWebhook — HTTP-обработчик уведомлений ЮKassa.
//
// Безопасность: тело уведомления не является доверенным (нет подписи) —
// статус платежа всегда перепроверяется запросом к API ЮKassa.
// Далее идемпотентная проводка через Billing.ConfirmByProvider.
type YooKassaWebhook struct {
	client *yookassa.Client
	bill   *Billing
	log    *slog.Logger
}

func NewYooKassaWebhook(client *yookassa.Client, bill *Billing, log *slog.Logger) *YooKassaWebhook {
	return &YooKassaWebhook{client: client, bill: bill, log: log}
}

func (h *YooKassaWebhook) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Event  string `json:"event"`
		Object struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"object"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Object.ID == "" {
		// всегда 200: повторные доставки ничего не изменят, а шум не нужен
		h.log.Warn("yookassa webhook: bad body", "err", err)
		w.WriteHeader(http.StatusOK)
		return
	}

	if body.Event != "payment.succeeded" && body.Event != "payment.canceled" {
		w.WriteHeader(http.StatusOK)
		return
	}

	// Перепроверяем статус через API — единственный достоверный источник.
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	status, err := h.client.GetPaymentStatus(ctx, body.Object.ID)
	if err != nil {
		// 500 → ЮKassa повторит доставку позже
		h.log.Warn("yookassa webhook: status check failed", "payment", body.Object.ID, "err", err)
		http.Error(w, "upstream check failed", http.StatusBadGateway)
		return
	}
	if status != "succeeded" && status != "canceled" {
		// промежуточный/неизвестный статус — платежи остаются pending до
		// повторной доставки или сверки
		w.WriteHeader(http.StatusOK)
		return
	}

	if status == "canceled" {
		// подтверждённая отмена: закрываем локальные payment/order
		if err := h.bill.CancelByProvider(ctx, "yookassa", body.Object.ID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				h.log.Info("yookassa webhook: unknown canceled payment, ignoring", "payment", body.Object.ID)
				w.WriteHeader(http.StatusOK)
				return
			}
			h.log.Error("yookassa webhook: cancel failed", "payment", body.Object.ID, "err", err)
			http.Error(w, "internal", http.StatusInternalServerError)
			return
		}
		h.log.Info("yookassa webhook: payment canceled", "payment", body.Object.ID)
		w.WriteHeader(http.StatusOK)
		return
	}

	if err := h.bill.ConfirmByProvider(ctx, "yookassa", body.Object.ID, time.Now()); err != nil {
		// ErrNotFound (чужой webhook) — молча 200; реальные ошибки — 500 на повтор
		if errors.Is(err, store.ErrNotFound) {
			h.log.Info("yookassa webhook: unknown payment, ignoring", "payment", body.Object.ID)
			w.WriteHeader(http.StatusOK)
			return
		}
		h.log.Error("yookassa webhook: confirm failed", "payment", body.Object.ID, "err", err)
		http.Error(w, "internal", http.StatusInternalServerError)
		return
	}
	// Запоминаем способ оплаты для автопродления (если ЮKassa его сохранила).
	h.bill.SaveUserPaymentMethod(ctx, h.client.PaymentMethod, body.Object.ID)
	w.WriteHeader(http.StatusOK)
}

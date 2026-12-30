// Package yookassa — клиент API ЮKassa (https://yookassa.ru/developers).
package yookassa

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const defaultBase = "https://api.yookassa.ru/v3"

// Client — HTTP-клиент ЮKassa. Авторизация: shopId:secretKey (Basic).
type Client struct {
	base   string
	shopID string
	secret string
	http   *http.Client
}

func New(shopID, secret string) *Client {
	return &Client{
		base:   defaultBase,
		shopID: shopID,
		secret: secret,
		http:   &http.Client{Timeout: 15 * time.Second},
	}
}

// SetBase переопределяет адрес API (для тестов с фейковым сервером).
func (c *Client) SetBase(b string) { c.base = b }

// CreatePayment создаёт платёж и возвращает (paymentID, confirmationURL).
// Idempotence-Key генерируется из description+суммы+времени — для повторных
// вызовов того же заказа ключ должен быть стабильным, поэтому передаётся снаружи.
func (c *Client) CreatePayment(ctx context.Context, idempotenceKey string, amountKop int64, description, returnUrl string) (id, confirmURL string, err error) {
	r, err := c.CreatePaymentSaved(ctx, idempotenceKey, amountKop, description, returnUrl, true)
	if err != nil {
		return "", "", err
	}
	return r.ID, r.ConfirmURL, nil
}

// PaymentResult — созданный платёж: ID и (для редирект-сценария) ссылка на оплату.
type PaymentResult struct {
	ID         string
	ConfirmURL string
}

// CreatePaymentSaved создаёт платёж, при save=true просит ЮKassa сохранить
// способ оплаты для будущих автосписаний.
func (c *Client) CreatePaymentSaved(ctx context.Context, idempotenceKey string, amountKop int64, description, returnUrl string, save bool) (*PaymentResult, error) {
	body := map[string]any{
		"amount":       amountJSON(amountKop),
		"capture":      true,
		"description":  description,
		"confirmation": map[string]any{"type": "redirect", "return_url": returnUrl},
	}
	if save {
		body["save_payment_method"] = true
	}
	var resp struct {
		ID            string `json:"id"`
		PaymentMethod struct {
			ID    string `json:"id"`
			Saved bool   `json:"saved"`
			Title string `json:"title"`
		} `json:"payment_method"`
		Confirmation struct {
			ConfirmationURL string `json:"confirmation_url"`
		} `json:"confirmation"`
	}
	if err := c.do(ctx, http.MethodPost, "/payments", idempotenceKey, body, &resp); err != nil {
		return nil, err
	}
	return &PaymentResult{ID: resp.ID, ConfirmURL: resp.Confirmation.ConfirmationURL}, nil
}

// CreateRecurrentPayment списывает деньги сохранённым способом оплаты
// (без редиректа). capture=true — списание сразу.
func (c *Client) CreateRecurrentPayment(ctx context.Context, idempotenceKey string, amountKop int64, description, paymentMethodID string) (id string, err error) {
	body := map[string]any{
		"amount":            amountJSON(amountKop),
		"capture":           true,
		"description":       description,
		"payment_method_id": paymentMethodID,
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := c.do(ctx, http.MethodPost, "/payments", idempotenceKey, body, &resp); err != nil {
		return "", err
	}
	return resp.ID, nil
}

// PaymentMethod возвращает сохранённый способ оплаты и его маску для показа.
func (c *Client) PaymentMethod(ctx context.Context, paymentID string) (methodID, title string, err error) {
	var resp struct {
		PaymentMethod struct {
			ID    string `json:"id"`
			Saved bool   `json:"saved"`
			Title string `json:"title"`
		} `json:"payment_method"`
	}
	if err := c.do(ctx, http.MethodGet, "/payments/"+paymentID, "", nil, &resp); err != nil {
		return "", "", err
	}
	if !resp.PaymentMethod.Saved || resp.PaymentMethod.ID == "" {
		return "", "", nil
	}
	return resp.PaymentMethod.ID, resp.PaymentMethod.Title, nil
}

// GetPaymentStatus возвращает актуальный статус платежа по его ID.
// Единственный достоверный источник статуса — API (webhook-ам не доверяем).
func (c *Client) GetPaymentStatus(ctx context.Context, id string) (status string, err error) {
	var resp struct {
		Status string `json:"status"`
	}
	if err := c.do(ctx, http.MethodGet, "/payments/"+id, "", nil, &resp); err != nil {
		return "", err
	}
	return resp.Status, nil
}

func (c *Client) do(ctx context.Context, method, path, idemKey string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rdr)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.shopID, c.secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idemKey != "" {
		req.Header.Set("Idempotence-Key", idemKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err   // транспортная ошибка: результат вызова НЕИЗВЕСТЕН
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &HTTPError{Method: method, Path: path, Status: resp.StatusCode, Body: string(b)}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// HTTPError — ошибка HTTP-ответа ЮKassa: код статуса позволяет отличить
// подтверждённый отказ (4xx) от неизвестного результата (5xx, 429).
type HTTPError struct {
	Method string
	Path   string
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("yookassa %s %s: %d %s", e.Method, e.Path, e.Status, e.Body)
}

// amountJSON — копейки → {"value":"200.00","currency":"RUB"}.
func amountJSON(kop int64) map[string]string {
	rub := strconv.FormatInt(kop/100, 10)
	k := kop % 100
	if k < 10 {
		rub += ".0" + strconv.FormatInt(k, 10)
	} else {
		rub += "." + strconv.FormatInt(k, 10)
	}
	return map[string]string{"value": rub, "currency": "RUB"}
}

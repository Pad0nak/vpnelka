package yookassa

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCreatePayment(t *testing.T) {
	var gotIdem, gotAuth, gotPath string
	var gotAmount string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotIdem = r.Header.Get("Idempotence-Key")
		u, p, _ := r.BasicAuth()
		gotAuth = u + ":" + p
		var body map[string]any
		decodeBody(r, &body)
		gotAmount = body["amount"].(map[string]any)["value"].(string)
		w.Write([]byte(`{"id":"test-pay-1","status":"pending","confirmation":{"type":"redirect","confirmation_url":"https://yookassa.ru/pay/123"}}`))
	}))
	defer srv.Close()

	c := New("shop-1", "secret-1")
	c.SetBase(srv.URL)
	id, url, err := c.CreatePayment(context.Background(), "idem-abc", 19900, "VPNelka 1 мес", "https://vpnelka.ru/ok")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if id != "test-pay-1" || url != "https://yookassa.ru/pay/123" {
		t.Fatalf("id=%q url=%q", id, url)
	}
	if gotPath != "/payments" || gotIdem != "idem-abc" || gotAuth != "shop-1:secret-1" {
		t.Fatalf("path=%q idem=%q auth=%q", gotPath, gotIdem, gotAuth)
	}
	if gotAmount != "199.00" {
		t.Fatalf("amount=%q", gotAmount)
	}
}

func TestAmountJSON(t *testing.T) {
	cases := map[int64]string{
		19900:   "199.00",
		20000:   "200.00",
		5:       "0.05",
		150:     "1.50",
		1000000: "10000.00",
	}
	for kop, want := range cases {
		a := amountJSON(kop)
		if a["value"] != want {
			t.Fatalf("kop=%d: want %q got %q", kop, want, a["value"])
		}
		if a["currency"] != "RUB" {
			t.Fatal("currency must be RUB")
		}
	}
}

func TestGetPaymentStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/payments/test-pay-1" {
			t.Errorf("wrong path %q", r.URL.Path)
		}
		w.Write([]byte(`{"id":"test-pay-1","status":"succeeded"}`))
	}))
	defer srv.Close()

	c := New("s", "k")
	c.SetBase(srv.URL)
	st, err := c.GetPaymentStatus(context.Background(), "test-pay-1")
	if err != nil || st != "succeeded" {
		t.Fatalf("status=%q err=%v", st, err)
	}
}

func TestAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"description":"Unauthorized"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()

	c := New("s", "bad")
	c.SetBase(srv.URL)
	if _, err := c.GetPaymentStatus(context.Background(), "x"); err == nil {
		t.Fatal("expected error")
	}
}

func decodeBody(r *http.Request, v any) {
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(r.Body); err == nil {
		_ = json.Unmarshal(buf.Bytes(), v)
	}
}

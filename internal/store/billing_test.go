package store

import (
	"testing"
	"time"
)

func TestTariffRepo(t *testing.T) {
	db, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	r := NewTariffRepo(db)

	id, err := r.Create(&Tariff{Name: "1 месяц", Days: 30, PriceKop: 20000, Active: true})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := r.Create(&Tariff{Name: "архив", Days: 90, PriceKop: 45000, Active: false}); err != nil {
		t.Fatalf("create2: %v", err)
	}

	active, err := r.List(true)
	if err != nil || len(active) != 1 || active[0].Name != "1 месяц" {
		t.Fatalf("list active: %+v err=%v", active, err)
	}
	all, err := r.List(false)
	if err != nil || len(all) != 2 {
		t.Fatalf("list all: %d", len(all))
	}

	tm, err := r.Get(id)
	if err != nil || tm.PriceKop != 20000 || !tm.Active {
		t.Fatalf("get: %+v err=%v", tm, err)
	}
	if err := r.SetActive(id, false); err != nil {
		t.Fatalf("set active: %v", err)
	}
	tm, _ = r.Get(id)
	if tm.Active {
		t.Fatal("must be inactive")
	}
	if err := r.SetActive(9999, true); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}


func TestOrderPaymentLifecycle(t *testing.T) {
	db, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	users := NewVpnUserRepo(db)
	userID, err := users.Create(&VpnUser{Note: "buyer"})
	if err != nil {
		t.Fatalf("user create: %v", err)
	}

	tariffs := NewTariffRepo(db)
	tID, err := tariffs.Create(&Tariff{Name: "1 мес", Days: 30, PriceKop: 20000, Active: true})
	if err != nil {
		t.Fatalf("tariff create: %v", err)
	}

	orders := NewOrderRepo(db)
	oID, err := orders.Create(userID, tID, 20000)
	if err != nil {
		t.Fatalf("order create: %v", err)
	}

	o, err := orders.Get(oID)
	if err != nil || o.Status != OrderPending || o.AmountKop != 20000 {
		t.Fatalf("order get: %+v err=%v", o, err)
	}
	if o.PaidAt != nil {
		t.Fatal("paid_at must be null")
	}

	// Идемпотентность MarkPaid: первый вызов true, второй false.
	now := time.Now()
	first, err := orders.MarkPaid(oID, now)
	if err != nil || !first {
		t.Fatalf("mark paid first: %v err=%v", first, err)
	}
	again, err := orders.MarkPaid(oID, now)
	if err != nil || again {
		t.Fatalf("mark paid second: %v err=%v", again, err)
	}
	o, _ = orders.Get(oID)
	if o.Status != OrderPaid || o.PaidAt == nil {
		t.Fatalf("order after paid: %+v", o)
	}

	// Платёж: создание, поиск по провайдеру, идемпотентный confirm.
	payments := NewPaymentRepo(db)
	pID, err := payments.Create(oID, "yookassa", "yp-123")
	if err != nil {
		t.Fatalf("payment create: %v", err)
	}
	p, err := payments.GetByProvider("yookassa", "yp-123")
	if err != nil || p.ID != pID || p.Status != PayPending {
		t.Fatalf("payment get: %+v err=%v", p, err)
	}
	ok, err := payments.MarkSucceeded(pID, now)
	if err != nil || !ok {
		t.Fatalf("payment confirm: %v err=%v", ok, err)
	}
	ok2, err := payments.MarkSucceeded(pID, now)
	if err != nil || ok2 {
		t.Fatalf("payment reconfirm: %v err=%v", ok2, err)
	}
	if _, err := payments.GetByProvider("yookassa", "nope"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

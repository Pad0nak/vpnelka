package store

import (
	"database/sql"
	"errors"
	"time"
)

// orderCols — канонический список колонок orders для scanOrder.
const orderCols = `id, vpn_user_id, tariff_id, status, amount_kop, created_at, paid_at, provider_payment_id, autopay, granted, grant_claimed_at`

// Tariff — тарифный план продажи.
type Tariff struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Days     int    `json:"days"`      // длительность в днях
	PriceKop int64  `json:"price_kop"` // цена в копейках
	Active   bool   `json:"active"`
}

type TariffRepo struct{ db *sql.DB }

func NewTariffRepo(db *sql.DB) *TariffRepo { return &TariffRepo{db: db} }

func (r *TariffRepo) Create(t *Tariff) (int64, error) {
	res, err := r.db.Exec(`INSERT INTO tariffs(name, days, price_kop, active) VALUES (?,?,?,?)`,
		t.Name, t.Days, t.PriceKop, b2i(t.Active))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (r *TariffRepo) List(activeOnly bool) ([]Tariff, error) {
	q := `SELECT id, name, days, price_kop, active FROM tariffs`
	if activeOnly {
		q += ` WHERE active=1`
	}
	q += ` ORDER BY price_kop`
	rows, err := r.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Tariff
	for rows.Next() {
		var t Tariff
		var active int
		if err := rows.Scan(&t.ID, &t.Name, &t.Days, &t.PriceKop, &active); err != nil {
			return nil, err
		}
		t.Active = active != 0
		out = append(out, t)
	}
	return out, rows.Err()
}

func (r *TariffRepo) Get(id int64) (*Tariff, error) {
	var t Tariff
	var active int
	err := r.db.QueryRow(`SELECT id, name, days, price_kop, active FROM tariffs WHERE id=?`, id).
		Scan(&t.ID, &t.Name, &t.Days, &t.PriceKop, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	t.Active = active != 0
	return &t, nil
}

func (r *TariffRepo) SetActive(id int64, active bool) error {
	res, err := r.db.Exec(`UPDATE tariffs SET active=? WHERE id=?`, b2i(active), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Order — заказ на продление/покупку подписки.
type Order struct {
	ID        int64      `json:"id"`
	VpnUserID int64      `json:"vpn_user_id"`
	TariffID  int64      `json:"tariff_id"`
	Status    string     `json:"status"` // pending | paid | failed | canceled
	AmountKop int64      `json:"amount_kop"`
	CreatedAt time.Time  `json:"created_at"`
	PaidAt    *time.Time `json:"paid_at"`
	// Autopay — заказ создан автосписанием (возобновляется тем же
	// idempotency key). ProviderPaymentID — ID платежа у провайдера,
	// запоминается durably сразу после успешного списания. Granted —
	// подписка по заказу выдана (0 = нет, -1 = выдаётся, 1 = выдана).
	ProviderPaymentID string `json:"provider_payment_id"`
	Autopay           bool   `json:"autopay"`
	Granted           int    `json:"granted"`
	// GrantClaimedAt — lease-время текущего claim выдачи: по нему отличаем
	// застрявший claim (краш процесса) от свежего чужого. НЕ равен paid_at.
	GrantClaimedAt *time.Time `json:"grant_claimed_at"`
}

// GrantGranted/GrantGranting/GrantNo — значения orders.granted.
const (
	GrantNo       = 0
	GrantGranting = -1
	GrantGranted  = 1
)

const (
	OrderPending  = "pending"
	OrderPaid     = "paid"
	OrderFailed   = "failed"
	OrderCanceled = "canceled"
)

type OrderRepo struct{ db *sql.DB }

func NewOrderRepo(db *sql.DB) *OrderRepo { return &OrderRepo{db: db} }

// Create создаёт pending-заказ с ценой тарифа на момент покупки.
func (r *OrderRepo) Create(vpnUserID, tariffID int64, amountKop int64) (int64, error) {
	res, err := r.db.Exec(`INSERT INTO orders(vpn_user_id, tariff_id, status, amount_kop, created_at) VALUES (?,?,?,?,?)`,
		vpnUserID, tariffID, OrderPending, amountKop, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// LastPaidByUser — последний оплаченный заказ юзера (основа для автосписания).
func (r *OrderRepo) LastPaidByUser(vpnUserID int64) (*Order, error) {
	return scanOrder(r.db.QueryRow(`SELECT id, vpn_user_id, tariff_id, status, amount_kop, created_at, paid_at, provider_payment_id, autopay, granted, grant_claimed_at
		FROM orders WHERE vpn_user_id=? AND status=? ORDER BY id DESC LIMIT 1`, vpnUserID, OrderPaid).Scan)
}

// Revenue — сумма оплаченных заказов (копейки) за всё время и за период.
func (r *OrderRepo) Revenue(since time.Time) (totalKop, periodKop int64, err error) {
	err = r.db.QueryRow(`SELECT COALESCE(SUM(amount_kop),0) FROM orders WHERE status=?`, OrderPaid).Scan(&totalKop)
	if err != nil {
		return 0, 0, err
	}
	err = r.db.QueryRow(`SELECT COALESCE(SUM(amount_kop),0) FROM orders WHERE status=? AND paid_at>=?`,
		OrderPaid, since.UTC().Format(time.RFC3339)).Scan(&periodKop)
	return totalKop, periodKop, err
}

// List — все заказы, новые сверху (для админки).
func (r *OrderRepo) List() ([]Order, error) {
	rows, err := r.db.Query(`SELECT id, vpn_user_id, tariff_id, status, amount_kop, created_at, paid_at, provider_payment_id, autopay, granted, grant_claimed_at
		FROM orders ORDER BY id DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Order
	for rows.Next() {
		o, err := scanOrder(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	return out, rows.Err()
}

func scanOrder(scan func(dest ...any) error) (*Order, error) {
	var o Order
	var paid sql.NullString
	var created string
	var autopay int
	var claimed sql.NullString
	if err := scan(&o.ID, &o.VpnUserID, &o.TariffID, &o.Status, &o.AmountKop, &created, &paid,
		&o.ProviderPaymentID, &autopay, &o.Granted, &claimed); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	o.Autopay = autopay != 0
	if claimed.Valid && claimed.String != "" {
		if t, e := time.Parse(time.RFC3339, claimed.String); e == nil {
			o.GrantClaimedAt = &t
		}
	}
	if e := parseTime(created, &o.CreatedAt); e != nil {
		return nil, e
	}
	if paid.Valid {
		t, e := time.Parse(time.RFC3339, paid.String)
		if e != nil {
			return nil, e
		}
		o.PaidAt = &t
	}
	return &o, nil
}

// parseDBTime парсит время в одном из двух форматов БД:
// RFC3339 (наши записи) или SQLite datetime('now') — "2006-01-02 15:04:05" (дефолт схемы, UTC).
func parseDBTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.ParseInLocation("2006-01-02 15:04:05", s, time.UTC)
}

func parseTime(s string, dst *time.Time) error {
	t, err := parseDBTime(s)
	if err != nil {
		return err
	}
	*dst = t
	return nil
}

func (r *OrderRepo) Get(id int64) (*Order, error) {
	return scanOrder(func(dest ...any) error {
		return r.db.QueryRow(`SELECT id, vpn_user_id, tariff_id, status, amount_kop, created_at, paid_at, provider_payment_id, autopay, granted, grant_claimed_at FROM orders WHERE id=?`, id).
			Scan(dest...)
	})
}

// CreateAutopay создаёт pending-заказ автосписания (orders.autopay=1).
func (r *OrderRepo) CreateAutopay(vpnUserID, tariffID int64, amountKop int64) (int64, error) {
	res, err := r.db.Exec(`INSERT INTO orders(vpn_user_id, tariff_id, status, amount_kop, created_at, autopay) VALUES (?,?,?,?,?,1)`,
		vpnUserID, tariffID, OrderPending, amountKop, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// LastPendingAutopay — незавершённый autopay-заказ юзера: возобновляемая
// попытка списания (повтор с тем же idempotency key безопасен).
func (r *OrderRepo) LastPendingAutopay(vpnUserID int64) (*Order, error) {
	return scanOrder(r.db.QueryRow(`SELECT `+orderCols+` FROM orders
		WHERE vpn_user_id=? AND autopay=1 AND status=? ORDER BY id DESC LIMIT 1`,
		vpnUserID, OrderPending).Scan)
}

// SetProviderPayment durably запоминает ID платежа провайдера на заказе.
func (r *OrderRepo) SetProviderPayment(id int64, providerID string) error {
	res, err := r.db.Exec(`UPDATE orders SET provider_payment_id=? WHERE id=?`, providerID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ClaimGrant атомарно берёт выдачу подписки по заказу: granted 0 → granting.
// Возвращает true, если claim выигран (двойного продления не будет).
// ClaimGrant атомарно берёт выдачу подписки по заказу: granted 0 → granting.
// Заодно перехватывает ЗАСТАРЕВШИЙ claim (granted=-1, оставшийся после сбоя
// процесса между ClaimGrant и MarkGranted): lease grant_claimed_at старше
// staleBefore. Пустой lease (legacy-заказы до миграции 0008) тоже перехватывается
// — новые claim'ы всегда пишут lease, пустота означает неизвестный возраст.
// paid_at для этого использовать нельзя (это время оплаты) — свежий чужой
// claim не перехватывается независимо от возраста заказа.
func (r *OrderRepo) ClaimGrant(id int64, staleBefore time.Time) (bool, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := r.db.Exec(`UPDATE orders SET granted=?, grant_claimed_at=? WHERE id=?
		AND (granted=? OR (granted=? AND (grant_claimed_at='' OR grant_claimed_at < ?)))`,
		GrantGranting, now, id, GrantNo, GrantGranting,
		staleBefore.UTC().Format(time.RFC3339))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ReleaseGrant откатывает claim при ошибке выдачи (заказ снова 0 — retry).
func (r *OrderRepo) ReleaseGrant(id int64) error {
	_, err := r.db.Exec(`UPDATE orders SET granted=? WHERE id=? AND granted=?`, GrantNo, id, GrantGranting)
	return err
}

// MarkGranted фиксирует успешную выдачу подписки по заказу.
func (r *OrderRepo) MarkGranted(id int64) error {
	res, err := r.db.Exec(`UPDATE orders SET granted=? WHERE id=? AND granted=?`, GrantGranted, id, GrantGranting)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListStuckAutopay — autopay-заказы pending, у списания которых уже есть
// provider_payment_id, но нет локальной записи платежа (сводится reconcile).
func (r *OrderRepo) ListStuckAutopay() ([]Order, error) {
	rows, err := r.db.Query(`SELECT `+orderCols+` FROM orders o
		WHERE o.autopay=1 AND o.status=? AND o.provider_payment_id <> ''
		AND NOT EXISTS (SELECT 1 FROM payments p WHERE p.order_id=o.id)`, OrderPending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanOrders(rows)
}

// ListUngranted — оплаченные заказы без выданной подписки (для reconcile:
// повторная выдача после временного сбоя grant).
func (r *OrderRepo) ListUngranted(olderThan time.Duration, now time.Time) ([]Order, error) {
	rows, err := r.db.Query(`SELECT `+orderCols+` FROM orders
		WHERE status=? AND (granted=? OR (granted=? AND (grant_claimed_at='' OR grant_claimed_at < ?)))
		AND paid_at < ?`, OrderPaid, GrantNo, GrantGranting,
		now.Add(-10*time.Minute).UTC().Format(time.RFC3339),
		now.Add(-5*time.Minute).UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanOrders(rows)
}

func scanOrders(rows *sql.Rows) ([]Order, error) {
	defer rows.Close()
	var out []Order
	for rows.Next() {
		o, err := scanOrder(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	return out, rows.Err()
}

// MarkPaid атомарно переводит pending-заказ в paid (идемпотентно по id).
// Возвращает true, если переход выполнен в этом вызове (не был оплачен ранее).
func (r *OrderRepo) MarkPaid(id int64, paidAt time.Time) (bool, error) {
	res, err := r.db.Exec(`UPDATE orders SET status=?, paid_at=? WHERE id=? AND status=?`,
		OrderPaid, paidAt.UTC().Format(time.RFC3339), id, OrderPending)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (r *OrderRepo) SetStatus(id int64, status string) error {
	res, err := r.db.Exec(`UPDATE orders SET status=? WHERE id=?`, status, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Payment — платёж провайдера, привязанный к заказу.
type Payment struct {
	ID          int64      `json:"id"`
	OrderID     int64      `json:"order_id"`
	Provider    string     `json:"provider"` // yookassa | manual | cryptobot | stars
	ProviderID  string     `json:"provider_id"`
	Status      string     `json:"status"` // pending | succeeded | canceled
	CreatedAt   time.Time  `json:"created_at"`
	ConfirmedAt *time.Time `json:"confirmed_at"`
}

const (
	PayPending   = "pending"
	PaySucceeded = "succeeded"
	PayCanceled  = "canceled"
)

type PaymentRepo struct{ db *sql.DB }

func NewPaymentRepo(db *sql.DB) *PaymentRepo { return &PaymentRepo{db: db} }

// Get возвращает платёж по внутреннему ID.
func (r *PaymentRepo) Get(id int64) (*Payment, error) {
	var p Payment
	var confirmed sql.NullString
	var created string
	err := r.db.QueryRow(`SELECT id, order_id, provider, provider_id, status, created_at, confirmed_at
		FROM payments WHERE id=?`, id).
		Scan(&p.ID, &p.OrderID, &p.Provider, &p.ProviderID, &p.Status, &created, &confirmed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := parseTime(created, &p.CreatedAt); err != nil {
		return nil, err
	}
	if confirmed.Valid {
		t, e := parseDBTime(confirmed.String)
		if e != nil {
			return nil, e
		}
		p.ConfirmedAt = &t
	}
	return &p, nil
}

func (r *PaymentRepo) Create(orderID int64, provider, providerID string) (int64, error) {
	res, err := r.db.Exec(`INSERT INTO payments(order_id, provider, provider_id, status, created_at) VALUES (?,?,?,?,?)`,
		orderID, provider, providerID, PayPending, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// GetByProvider находит платёж по (provider, provider_id) — ключ идемпотентности webhook'ов.
func (r *PaymentRepo) GetByProvider(provider, providerID string) (*Payment, error) {
	var p Payment
	var confirmed sql.NullString
	var created string
	err := r.db.QueryRow(`SELECT id, order_id, provider, provider_id, status, created_at, confirmed_at
		FROM payments WHERE provider=? AND provider_id=?`, provider, providerID).
		Scan(&p.ID, &p.OrderID, &p.Provider, &p.ProviderID, &p.Status, &created, &confirmed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := parseTime(created, &p.CreatedAt); err != nil {
		return nil, err
	}
	if confirmed.Valid {
		t, e := time.Parse(time.RFC3339, confirmed.String)
		p.ConfirmedAt = &t
		_ = e
	}
	return &p, nil
}

// MarkSucceeded атомарно переводит pending-платёж в succeeded.
// Возвращает true, если переход выполнен в этом вызове.
func (r *PaymentRepo) MarkSucceeded(id int64, at time.Time) (bool, error) {
	res, err := r.db.Exec(`UPDATE payments SET status=?, confirmed_at=? WHERE id=? AND status=?`,
		PaySucceeded, at.UTC().Format(time.RFC3339), id, PayPending)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (r *PaymentRepo) SetStatus(id int64, status string) error {
	res, err := r.db.Exec(`UPDATE payments SET status=? WHERE id=?`, status, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

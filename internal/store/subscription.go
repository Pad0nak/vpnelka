package store

import (
	"database/sql"
	"errors"
	"time"
)

// Subscription — подписка клиента: UUID для VLESS, инбаунд, срок и лимиты.
type Subscription struct {
	ID           int64     `json:"id"`
	VpnUserID    int64     `json:"vpn_user_id"`
	InboundID    int64     `json:"inbound_id"`
	UUID         string    `json:"uuid"`
	Active       bool      `json:"active"`
	ExpiresAt    time.Time `json:"expires_at"`
	TrafficLimit *int64    `json:"traffic_limit_bytes"` // байт; nil = безлимит
	TrafficUsed  int64     `json:"traffic_used_bytes"`
}

type SubscriptionRepo struct{ db *sql.DB }

func NewSubscriptionRepo(db *sql.DB) *SubscriptionRepo { return &SubscriptionRepo{db: db} }

func (r *SubscriptionRepo) Create(s *Subscription) (int64, error) {
	limit := any(nil)
	if s.TrafficLimit != nil {
		limit = *s.TrafficLimit
	}
	res, err := r.db.Exec(`INSERT INTO subscriptions(vpn_user_id, inbound_id, uuid, active, expires_at, traffic_limit_bytes)
		VALUES (?,?,?,?,?,?)`,
		s.VpnUserID, s.InboundID, s.UUID, b2i(s.Active), s.ExpiresAt.UTC().Format(time.RFC3339), limit)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (r *SubscriptionRepo) Get(id int64) (*Subscription, error) {
	return scanSub(r.db.QueryRow(`SELECT `+subCols+` FROM subscriptions WHERE id=?`, id).Scan)
}

const subCols = `id, vpn_user_id, inbound_id, uuid, active, expires_at, traffic_limit_bytes, traffic_used_bytes`

// scanSub читает одну подписку из строки.
func scanSub(scan func(dest ...any) error) (*Subscription, error) {
	var s Subscription
	var active int
	var expires string
	var limit sql.NullInt64
	err := scan(&s.ID, &s.VpnUserID, &s.InboundID, &s.UUID, &active, &expires, &limit, &s.TrafficUsed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.Active = active != 0
	s.TrafficLimit = nullableInt(limit)
	if s.ExpiresAt, err = time.Parse(time.RFC3339, expires); err != nil {
		return nil, err
	}
	return &s, nil
}

// ListExpired возвращает активные подписки, срок которых уже вышел.
func (r *SubscriptionRepo) ListExpired(now time.Time) ([]Subscription, error) {
	rows, err := r.db.Query(`SELECT id, vpn_user_id, inbound_id, uuid, active, expires_at, traffic_limit_bytes, traffic_used_bytes
		FROM subscriptions WHERE active=1 AND expires_at <= ?`, now.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		var s Subscription
		var active int
		var expires string
		var limit sql.NullInt64
		if err := rows.Scan(&s.ID, &s.VpnUserID, &s.InboundID, &s.UUID, &active, &expires, &limit, &s.TrafficUsed); err != nil {
			return nil, err
		}
		s.Active = active != 0
		s.TrafficLimit = nullableInt(limit)
		if s.ExpiresAt, err = time.Parse(time.RFC3339, expires); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetActiveByUserInbound возвращает активную подписку пользователя на инбаунде.
func (r *SubscriptionRepo) GetActiveByUserInbound(vpnUserID, inboundID int64) (*Subscription, error) {
	var s Subscription
	var active int
	var expires string
	var limit sql.NullInt64
	err := r.db.QueryRow(`SELECT id, vpn_user_id, inbound_id, uuid, active, expires_at, traffic_limit_bytes, traffic_used_bytes
		FROM subscriptions WHERE vpn_user_id=? AND inbound_id=? AND active=1 ORDER BY id LIMIT 1`,
		vpnUserID, inboundID).
		Scan(&s.ID, &s.VpnUserID, &s.InboundID, &s.UUID, &active, &expires, &limit, &s.TrafficUsed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.Active = active != 0
	s.TrafficLimit = nullableInt(limit)
	if err := parseTime(expires, &s.ExpiresAt); err != nil {
		return nil, err
	}
	return &s, nil
}

// ListActive возвращает все активные подписки.
func (r *SubscriptionRepo) ListActive() ([]Subscription, error) {	rows, err := r.db.Query(`SELECT id, vpn_user_id, inbound_id, uuid, active, expires_at, traffic_limit_bytes, traffic_used_bytes
		FROM subscriptions WHERE active=1 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		var s Subscription
		var active int
		var expires string
		var limit sql.NullInt64
		if err := rows.Scan(&s.ID, &s.VpnUserID, &s.InboundID, &s.UUID, &active, &expires, &limit, &s.TrafficUsed); err != nil {
			return nil, err
		}
		s.Active = active != 0
		s.TrafficLimit = nullableInt(limit)
		if err := parseTime(expires, &s.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Extend продлевает подписку: срок = максимум(текущий, now) + дни; активирует.
func (r *SubscriptionRepo) Extend(id int64, days int, now time.Time) error {
	s, err := r.Get(id)
	if err != nil {
		return err
	}
	base := s.ExpiresAt
	if base.Before(now) {
		base = now
	}
	newExp := base.AddDate(0, 0, days)
	res, err := r.db.Exec(`UPDATE subscriptions SET active=1, autopay_attempt_at=NULL, expires_at=? WHERE id=?`,
		newExp.UTC().Format(time.RFC3339), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Deactivate отключает подписку (автостоп по истечении).
func (r *SubscriptionRepo) Deactivate(id int64) error {
	res, err := r.db.Exec(`UPDATE subscriptions SET active=0 WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// GetLatestByUserInbound — последняя подписка юзера на инбаунде (в т.ч. неактивная).
// Нужна для повторной выдачи: переиспользуем UUID, чтобы у клиента не менялся конфиг.
func (r *SubscriptionRepo) GetLatestByUserInbound(vpnUserID, inboundID int64) (*Subscription, error) {
	return scanSub(r.db.QueryRow(`SELECT `+subCols+` FROM subscriptions
		WHERE vpn_user_id=? AND inbound_id=? ORDER BY id DESC LIMIT 1`, vpnUserID, inboundID).Scan)
}

// GetLatestByUser — последняя подписка юзера по всем инбаундам (для продления
// именно её: UUID и конфиг клиента не должны меняться при автопродлении).
func (r *SubscriptionRepo) GetLatestByUser(vpnUserID int64) (*Subscription, error) {
	return scanSub(r.db.QueryRow(`SELECT `+subCols+` FROM subscriptions
		WHERE vpn_user_id=? ORDER BY id DESC LIMIT 1`, vpnUserID).Scan)
}

// GetActiveByUser — активная подписка юзера по всем инбаундам (для уведомлений
// о продлении без перебора инбаундов).
func (r *SubscriptionRepo) GetActiveByUser(vpnUserID int64) (*Subscription, error) {
	return scanSub(r.db.QueryRow(`SELECT `+subCols+` FROM subscriptions
		WHERE vpn_user_id=? AND active=1 ORDER BY id DESC LIMIT 1`, vpnUserID).Scan)
}

// SetInbound меняет инбаунд подписки.
func (r *SubscriptionRepo) SetInbound(id, inboundID int64) error {
	res, err := r.db.Exec(`UPDATE subscriptions SET inbound_id=? WHERE id=?`, inboundID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddTraffic прибавляет дельту к счётчику израсходованного трафика подписки.
func (r *SubscriptionRepo) AddTraffic(id, deltaBytes int64) error {
	_, err := r.db.Exec(`UPDATE subscriptions SET traffic_used_bytes = traffic_used_bytes + ? WHERE id=?`, deltaBytes, id)
	return err
}

func nullableInt(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	x := v.Int64
	return &x
}

// List — все подписки (для админки), новые сверху.
func (r *SubscriptionRepo) List() ([]Subscription, error) {
	rows, err := r.db.Query(`SELECT id, vpn_user_id, inbound_id, uuid, active, expires_at, traffic_limit_bytes, traffic_used_bytes
		FROM subscriptions ORDER BY id DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		var s Subscription
		var active int
		var expires string
		var limit sql.NullInt64
		if err := rows.Scan(&s.ID, &s.VpnUserID, &s.InboundID, &s.UUID, &active, &expires, &limit, &s.TrafficUsed); err != nil {
			return nil, err
		}
		s.Active = active != 0
		s.TrafficLimit = nullableInt(limit)
		if s.ExpiresAt, err = time.Parse(time.RFC3339, expires); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListExpiringSoon — активные подписки, истекающие в пределах within и без
// отправленного напоминания. Для рассылки «продлите заранее».
func (r *SubscriptionRepo) ListExpiringSoon(now time.Time, within time.Duration) ([]Subscription, error) {
	limit := now.Add(within).UTC().Format(time.RFC3339)
	rows, err := r.db.Query(`SELECT id, vpn_user_id, inbound_id, uuid, active, expires_at, traffic_limit_bytes, traffic_used_bytes
		FROM subscriptions
		WHERE active=1 AND expiry_notified_at IS NULL AND expires_at > ? AND expires_at <= ?
		ORDER BY expires_at`, now.UTC().Format(time.RFC3339), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		var s Subscription
		var active int
		var expires string
		var lim sql.NullInt64
		if err := rows.Scan(&s.ID, &s.VpnUserID, &s.InboundID, &s.UUID, &active, &expires, &lim, &s.TrafficUsed); err != nil {
			return nil, err
		}
		s.Active = active != 0
		s.TrafficLimit = nullableInt(lim)
		if s.ExpiresAt, err = time.Parse(time.RFC3339, expires); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// MarkExpiryNotified помечает подписку как «напоминание отправлено».
func (r *SubscriptionRepo) MarkExpiryNotified(id int64, at time.Time) error {
	_, err := r.db.Exec(`UPDATE subscriptions SET expiry_notified_at=? WHERE id=?`, at.UTC().Format(time.RFC3339), id)
	return err
}

// ListAutopayDue — активные подписки к автосписанию: истекают в пределах within,
// у юзера есть сохранённый способ оплаты и включено автопродление,
// попытки в этом цикле ещё не было.
func (r *SubscriptionRepo) ListAutopayDue(now time.Time, within time.Duration) ([]Subscription, error) {
	rows, err := r.db.Query(`SELECT s.id, s.vpn_user_id, s.inbound_id, s.uuid, s.active, s.expires_at,
			s.traffic_limit_bytes, s.traffic_used_bytes
		FROM subscriptions s JOIN vpn_users u ON u.id = s.vpn_user_id
		WHERE s.active=1 AND (s.autopay_attempt_at IS NULL
			OR EXISTS (SELECT 1 FROM orders o WHERE o.vpn_user_id = s.vpn_user_id
				AND o.autopay=1 AND o.status='pending'))
			AND u.autopay=1 AND COALESCE(u.payment_method_id,'') <> ''
			AND s.expires_at > ? AND s.expires_at <= ?
		ORDER BY s.expires_at`, now.UTC().Format(time.RFC3339), now.Add(within).UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Subscription
	for rows.Next() {
		var s Subscription
		var active int
		var expires string
		var lim sql.NullInt64
		if err := rows.Scan(&s.ID, &s.VpnUserID, &s.InboundID, &s.UUID, &active, &expires, &lim, &s.TrafficUsed); err != nil {
			return nil, err
		}
		s.Active = active != 0
		s.TrafficLimit = nullableInt(lim)
		if s.ExpiresAt, err = time.Parse(time.RFC3339, expires); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// MarkAutopayAttempt отмечает попытку автосписания (сбрасывается при продлении).
func (r *SubscriptionRepo) MarkAutopayAttempt(id int64, at time.Time) error {
	_, err := r.db.Exec(`UPDATE subscriptions SET autopay_attempt_at=? WHERE id=?`, at.UTC().Format(time.RFC3339), id)
	return err
}

// ClaimAutopay атомарно занимает подписку под автосписание: помечает попытку
// ТОЛЬКО если отметки ещё нет. Возвращает false, если подписку уже взял
// другой воркер (двойного списания не будет).
func (r *SubscriptionRepo) ClaimAutopay(id int64, at time.Time) (bool, error) {
	res, err := r.db.Exec(`UPDATE subscriptions SET autopay_attempt_at=? WHERE id=? AND autopay_attempt_at IS NULL`,
		at.UTC().Format(time.RFC3339), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ClearAutopayAttempt снимает отметку (после успешного продления).
func (r *SubscriptionRepo) ClearAutopayAttempt(id int64) error {
	_, err := r.db.Exec(`UPDATE subscriptions SET autopay_attempt_at=NULL WHERE id=?`, id)
	return err
}

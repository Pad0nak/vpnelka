package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// VpnUser — клиент VPN-сервиса.
type VpnUser struct {
	ID         int64   `json:"id"`
	TelegramID *int64  `json:"telegram_id"`
	Email      *string `json:"email"`
	Note       string  `json:"note"`
}

type VpnUserRepo struct{ db *sql.DB }

func NewVpnUserRepo(db *sql.DB) *VpnUserRepo { return &VpnUserRepo{db: db} }

func (r *VpnUserRepo) Create(u *VpnUser) (int64, error) {
	res, err := r.db.Exec(`INSERT INTO vpn_users(telegram_id, email, note) VALUES (?,?,?)`,
		u.TelegramID, u.Email, u.Note)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (r *VpnUserRepo) Get(id int64) (*VpnUser, error) {
	var u VpnUser
	err := r.db.QueryRow(`SELECT id, telegram_id, email, note FROM vpn_users WHERE id=?`, id).
		Scan(&u.ID, &u.TelegramID, &u.Email, &u.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (r *VpnUserRepo) GetByTelegramID(tid int64) (*VpnUser, error) {
	var u VpnUser
	err := r.db.QueryRow(`SELECT id, telegram_id, email, note FROM vpn_users WHERE telegram_id=?`, tid).
		Scan(&u.ID, &u.TelegramID, &u.Email, &u.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// NewUUID генерирует UUIDv4 для клиента VLESS.
func NewUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	dst := make([]byte, 36)
	hex.Encode(dst, b[:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], b[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], b[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], b[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:], b[10:])
	return string(dst), nil
}

// NewUUIDMust — паникует при ошибке rand (практически невозможной); для тестов и простых мест.
func NewUUIDMust() string {
	s, err := NewUUID()
	if err != nil {
		panic(err)
	}
	return s
}

// ExpireNowForTest — тестовый хелпер: принудительно выставляет срок подписки.
func (r *SubscriptionRepo) ExpireNowForTest(id int64, at time.Time) error {
	_, err := r.db.Exec(`UPDATE subscriptions SET expires_at=? WHERE id=?`, at.UTC().Format(time.RFC3339), id)
	return err
}

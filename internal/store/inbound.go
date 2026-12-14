package store

import (
	"database/sql"
	"errors"
)

// Inbound — инбаунд Xray на ноде (тег + порт + протокол).
type Inbound struct {
	ID       int64  `json:"id"`
	NodeID   int64  `json:"node_id"`
	Tag      string `json:"tag"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

type InboundRepo struct{ db *sql.DB }

func NewInboundRepo(db *sql.DB) *InboundRepo { return &InboundRepo{db: db} }

func (r *InboundRepo) Create(in *Inbound) (int64, error) {
	res, err := r.db.Exec(`INSERT INTO inbounds(node_id, tag, port, protocol) VALUES (?,?,?,?)`,
		in.NodeID, in.Tag, in.Port, in.Protocol)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListAll возвращает все инбаунды (для выбора инбаунда по умолчанию).
func (r *InboundRepo) ListAll() ([]Inbound, error) {
	rows, err := r.db.Query(`SELECT id, node_id, tag, port, protocol FROM inbounds ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Inbound
	for rows.Next() {
		var in Inbound
		if err := rows.Scan(&in.ID, &in.NodeID, &in.Tag, &in.Port, &in.Protocol); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

func (r *InboundRepo) ListByNode(nodeID int64) ([]Inbound, error) {
	rows, err := r.db.Query(`SELECT id, node_id, tag, port, protocol FROM inbounds WHERE node_id=? ORDER BY id`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Inbound
	for rows.Next() {
		var in Inbound
		if err := rows.Scan(&in.ID, &in.NodeID, &in.Tag, &in.Port, &in.Protocol); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

func (r *InboundRepo) Get(id int64) (*Inbound, error) {
	var in Inbound
	err := r.db.QueryRow(`SELECT id, node_id, tag, port, protocol FROM inbounds WHERE id=?`, id).
		Scan(&in.ID, &in.NodeID, &in.Tag, &in.Port, &in.Protocol)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &in, nil
}

func (r *InboundRepo) Delete(id int64) error {
	res, err := r.db.Exec(`DELETE FROM inbounds WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

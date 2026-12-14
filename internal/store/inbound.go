package store

import (
	"database/sql"
	"errors"
)

// Транспортные параметры инбаунда (как клиент подключается к нему).
const (
	SecNone    = "none"
	SecTLS     = "tls"
	SecReality = "reality"
)

// Inbound — инбаунд Xray на ноде: тег, порт, протокол и параметры транспорта.
type Inbound struct {
	ID       int64  `json:"id"`
	NodeID   int64  `json:"node_id"`
	Tag      string `json:"tag"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
	Network  string `json:"network"` // tcp | ws | grpc | xhttp

	// Транспортная безопасность. security=none — открытый текст.
	Security    string `json:"security"`
	SNI         string `json:"sni"`
	Fingerprint string `json:"fingerprint"`
	PublicKey   string `json:"public_key"` // reality pbk
	ShortID     string `json:"short_id"`   // reality sid
	Flow        string `json:"flow"`       // напр. xtls-rprx-vision
}

type InboundRepo struct{ db *sql.DB }

func NewInboundRepo(db *sql.DB) *InboundRepo { return &InboundRepo{db: db} }

const inboundCols = `id, node_id, tag, port, protocol, network, security, sni, fingerprint, public_key, short_id, flow`

func scanInbound(scan func(dest ...any) error) (*Inbound, error) {
	var in Inbound
	var network, security sql.NullString
	var sni, fp, pk, sid, flow sql.NullString
	err := scan(&in.ID, &in.NodeID, &in.Tag, &in.Port, &in.Protocol, &network,
		&security, &sni, &fp, &pk, &sid, &flow)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	in.Network = network.String
	if in.Network == "" {
		in.Network = "tcp"
	}
	in.Security = security.String
	if in.Security == "" {
		in.Security = SecNone
	}
	in.SNI, in.Fingerprint, in.PublicKey, in.ShortID, in.Flow = sni.String, fp.String, pk.String, sid.String, flow.String
	return &in, nil
}

func (r *InboundRepo) Create(in *Inbound) (int64, error) {
	if in.Network == "" {
		in.Network = "tcp"
	}
	if in.Security == "" {
		in.Security = SecNone
	}
	res, err := r.db.Exec(`INSERT INTO inbounds(node_id, tag, port, protocol, network, security, sni, fingerprint, public_key, short_id, flow)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		in.NodeID, in.Tag, in.Port, in.Protocol, in.Network, in.Security,
		in.SNI, in.Fingerprint, in.PublicKey, in.ShortID, in.Flow)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListAll возвращает все инбаунды (для выбора инбаунда по умолчанию).
func (r *InboundRepo) ListAll() ([]Inbound, error) {
	rows, err := r.db.Query(`SELECT ` + inboundCols + ` FROM inbounds ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Inbound
	for rows.Next() {
		in, err := scanInbound(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *in)
	}
	return out, rows.Err()
}

func (r *InboundRepo) ListByNode(nodeID int64) ([]Inbound, error) {
	rows, err := r.db.Query(`SELECT `+inboundCols+` FROM inbounds WHERE node_id=? ORDER BY id`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Inbound
	for rows.Next() {
		in, err := scanInbound(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *in)
	}
	return out, rows.Err()
}

func (r *InboundRepo) Get(id int64) (*Inbound, error) {
	return scanInbound(r.db.QueryRow(`SELECT `+inboundCols+` FROM inbounds WHERE id=?`, id).Scan)
}

// Update сохраняет изменяемые поля инбаунда (транспорт и порт).
func (r *InboundRepo) Update(in *Inbound) error {
	res, err := r.db.Exec(`UPDATE inbounds SET port=?, network=?, security=?, sni=?,
		fingerprint=?, public_key=?, short_id=?, flow=? WHERE id=?`,
		in.Port, in.Network, in.Security, in.SNI, in.Fingerprint,
		in.PublicKey, in.ShortID, in.Flow, in.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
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

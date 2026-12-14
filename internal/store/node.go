package store

import (
	"database/sql"
	"errors"
)

// ErrNotFound — запись не найдена.
var ErrNotFound = errors.New("not found")

// Node — VPN-нода с Xray-core и открытым gRPC API.
type Node struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	APIAddr string `json:"api_addr"` // host:port gRPC API Xray
	Remark  string `json:"remark"`
	Host    string `json:"host"` // публичный адрес для клиентских подключений
}

type NodeRepo struct{ db *sql.DB }

func NewNodeRepo(db *sql.DB) *NodeRepo { return &NodeRepo{db: db} }

func (r *NodeRepo) Create(n *Node) (int64, error) {
	res, err := r.db.Exec(`INSERT INTO nodes(name, api_addr, remark, host) VALUES (?,?,?,?)`,
		n.Name, n.APIAddr, n.Remark, n.Host)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (r *NodeRepo) List() ([]Node, error) {
	rows, err := r.db.Query(`SELECT id, name, api_addr, remark, host FROM nodes ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Node
	for rows.Next() {
		var n Node
		if err := rows.Scan(&n.ID, &n.Name, &n.APIAddr, &n.Remark, &n.Host); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (r *NodeRepo) Get(id int64) (*Node, error) {
	var n Node
	err := r.db.QueryRow(`SELECT id, name, api_addr, remark, host FROM nodes WHERE id=?`, id).
		Scan(&n.ID, &n.Name, &n.APIAddr, &n.Remark, &n.Host)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}

func (r *NodeRepo) Delete(id int64) error {
	res, err := r.db.Exec(`DELETE FROM nodes WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Update сохраняет изменяемые поля ноды.
func (r *NodeRepo) Update(n *Node) error {
	res, err := r.db.Exec(`UPDATE nodes SET name=?, api_addr=?, host=?, remark=? WHERE id=?`,
		n.Name, n.APIAddr, n.Host, n.Remark, n.ID)
	if err != nil {
		return err
	}
	if cnt, _ := res.RowsAffected(); cnt == 0 {
		return ErrNotFound
	}
	return nil
}

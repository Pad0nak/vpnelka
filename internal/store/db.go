package store

import "database/sql"

// DB — агрегат всех репозиториев поверх одного соединения.
type DB struct {
	*sql.DB
	Nodes    *NodeRepo
	Inbounds *InboundRepo
	Users    *VpnUserRepo
	Subs     *SubscriptionRepo
	Tariffs  *TariffRepo
	Orders   *OrderRepo
	Payments *PaymentRepo
}

// OpenDB открывает БД и собирает репозитории.
func OpenDB(path string) (*DB, error) {
	sqldb, err := Open(path)
	if err != nil {
		return nil, err
	}
	return &DB{
		DB:       sqldb,
		Nodes:    NewNodeRepo(sqldb),
		Inbounds: NewInboundRepo(sqldb),
		Users:    NewVpnUserRepo(sqldb),
		Subs:     NewSubscriptionRepo(sqldb),
		Tariffs:  NewTariffRepo(sqldb),
		Orders:   NewOrderRepo(sqldb),
		Payments: NewPaymentRepo(sqldb),
	}, nil
}

package store

import (
	"path/filepath"
	"testing"
)

func TestOpenAndMigrate(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	var tables int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&tables); err != nil {
		t.Fatalf("count tables: %v", err)
	}
	// nodes, inbounds, vpn_users, subscriptions, tariffs, orders, payments, schema_migrations
	if tables != 8 {
		t.Fatalf("expected 8 tables, got %d", tables)
	}

	// Повторное открытие не должно падать (миграции идемпотентны).
	db2, err := Open(filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	db2.Close()
}

func TestMigrateTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "twice.db")
	db, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// Вторая миграция на той же БД — ничего нового применять не должно.
	if err := migrate(db); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	db.Close()
}

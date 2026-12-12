package store

import (
	"testing"
)

func TestNodeRepoCRUD(t *testing.T) {
	db, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	repo := NewNodeRepo(db)

	id, err := repo.Create(&Node{Name: "node1", APIAddr: "127.0.0.1:10085"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	got, err := repo.Get(id)
	if err != nil || got.Name != "node1" || got.APIAddr != "127.0.0.1:10085" {
		t.Fatalf("get: %+v err=%v", got, err)
	}

	if err := repo.Delete(id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := repo.Get(id); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestVpnUserByTelegram(t *testing.T) {
	db, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	repo := NewVpnUserRepo(db)

	tid := int64(123456789)
	id, err := repo.Create(&VpnUser{TelegramID: &tid})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	u, err := repo.GetByTelegramID(tid)
	if err != nil || u.ID != id {
		t.Fatalf("get by telegram: %+v err=%v", u, err)
	}
	if _, err := repo.GetByTelegramID(1); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	u2, err := repo.Get(id)
	if err != nil || u2.TelegramID == nil || *u2.TelegramID != tid {
		t.Fatalf("get: %+v err=%v", u2, err)
	}
}

func TestNewUUID(t *testing.T) {
	a, err := NewUUID()
	if err != nil {
		t.Fatalf("uuid: %v", err)
	}
	b, _ := NewUUID()
	if a == b {
		t.Fatal("uuids must differ")
	}
	if len(a) != 36 || a[8] != '-' || a[13] != '-' || a[18] != '-' || a[23] != '-' {
		t.Fatalf("bad uuid format: %s", a)
	}
	if a[14] != '4' {
		t.Fatalf("expected v4 uuid: %s", a)
	}
}

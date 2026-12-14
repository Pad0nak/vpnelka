package store

import (
	"testing"
	"time"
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

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

func TestInboundRepo(t *testing.T) {
	db, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	nodes := NewNodeRepo(db)
	nodeID, err := nodes.Create(&Node{Name: "n1", APIAddr: "127.0.0.1:10085"})
	if err != nil {
		t.Fatalf("node create: %v", err)
	}

	inbounds := NewInboundRepo(db)
	inID, err := inbounds.Create(&Inbound{NodeID: nodeID, Tag: "vless-in", Port: 443, Protocol: "vless"})
	if err != nil {
		t.Fatalf("inbound create: %v", err)
	}

	list, err := inbounds.ListByNode(nodeID)
	if err != nil || len(list) != 1 || list[0].Tag != "vless-in" {
		t.Fatalf("list: %+v err=%v", list, err)
	}

	got, err := inbounds.Get(inID)
	if err != nil || got.Port != 443 || got.Protocol != "vless" {
		t.Fatalf("get: %+v err=%v", got, err)
	}
	if err := inbounds.Delete(inID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := inbounds.Get(inID); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestSubscriptionLifecycle(t *testing.T) {
	db, err := Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	nodes := NewNodeRepo(db)
	nodeID, _ := nodes.Create(&Node{Name: "n1", APIAddr: "127.0.0.1:10085"})
	inbounds := NewInboundRepo(db)
	inID, _ := inbounds.Create(&Inbound{NodeID: nodeID, Tag: "vless-in", Port: 443, Protocol: "vless"})
	users := NewVpnUserRepo(db)
	userID, _ := users.Create(&VpnUser{Note: "test"})

	subs := NewSubscriptionRepo(db)
	now := time.Now()
	limit := int64(100 * 1024 * 1024)
	id, err := subs.Create(&Subscription{
		VpnUserID: userID, InboundID: inID, UUID: NewUUIDMust(),
		Active: true, ExpiresAt: now.Add(30 * 24 * time.Hour), TrafficLimit: &limit,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	s, err := subs.Get(id)
	if err != nil || !s.Active || s.TrafficLimit == nil || *s.TrafficLimit != limit {
		t.Fatalf("get: %+v err=%v", s, err)
	}

	// Продление от будущего срока: срок сдвигается на 30 дней от expires, не от now.
	if err := subs.Extend(id, 30, now); err != nil {
		t.Fatalf("extend: %v", err)
	}
	s2, _ := subs.Get(id)
	want := s.ExpiresAt.AddDate(0, 0, 30)
	if !s2.ExpiresAt.Equal(want) {
		t.Fatalf("extend from future: want %v, got %v", want, s2.ExpiresAt)
	}

	// Продление от истёкшего срока: от now.
	past := now.Add(-48 * time.Hour)
	if err := subs.ExpireNowForTest(id, past); err != nil {
		t.Fatalf("test expire: %v", err)
	}
	if err := subs.Extend(id, 14, now); err != nil {
		t.Fatalf("extend expired: %v", err)
	}
	s3, _ := subs.Get(id)
	want3 := now.AddDate(0, 0, 14)
	if !s3.ExpiresAt.Equal(want3.Truncate(time.Second)) && !s3.ExpiresAt.Truncate(time.Second).Equal(want3.Truncate(time.Second)) {
		// сравниваем с точностью до секунды: DB хранит RFC3339 без долей
		if diff := absDuration(s3.ExpiresAt.Sub(want3)); diff > 2*time.Second {
			t.Fatalf("extend from now: want %v, got %v", want3, s3.ExpiresAt)
		}
	}
	if !s3.Active {
		t.Fatal("must be active after extend")
	}

	// Автостоп: деактивация + попадание в ListExpired до деактивации.
	expired, err := subs.ListExpired(now)
	if err != nil {
		t.Fatalf("list expired: %v", err)
	}
	found := false
	for _, e := range expired {
		if e.ID == id {
			found = true
		}
	}
	if found {
		t.Fatal("freshly extended subscription must not be expired")
	}
	if err := subs.Deactivate(id); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	s4, _ := subs.Get(id)
	if s4.Active {
		t.Fatal("must be deactivated")
	}
	if _, err := subs.Get(9999); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}


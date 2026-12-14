package service

import (
	"context"
	"testing"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
)

// fakeNode — управляемая фейковая нода для тестов менеджера.
type fakeNode struct {
	users   map[string]string // email -> uuid
	fail    bool
	calls   int
}

func (f *fakeNode) AddVLESSUser(_ context.Context, tag, email, uuid string) error {
	f.calls++
	if f.fail {
		return errFake
	}
	f.users[email] = uuid
	return nil
}

func (f *fakeNode) RemoveVLESSUser(_ context.Context, tag, email string) error {
	f.calls++
	if f.fail {
		return errFake
	}
	delete(f.users, email)
	return nil
}

func (f *fakeNode) Close() error { return nil }

var errFake = &fakeError{}

type fakeError struct{}

func (*fakeError) Error() string { return "fake node error" }

func setupManager(t *testing.T) (*VpnManager, *fakeNode) {
	t.Helper()
	db, err := store.OpenDB(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	nodeID, err := db.Nodes.Create(&store.Node{Name: "n1", APIAddr: "fake:1"})
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	inID, err := db.Inbounds.Create(&store.Inbound{NodeID: nodeID, Tag: "vless-in", Port: 443, Protocol: "vless"})
	if err != nil {
		t.Fatalf("inbound: %v", err)
	}
	_ = inID
	userID, err := db.Users.Create(&store.VpnUser{Note: "u"})
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	_ = userID

	fn := &fakeNode{users: map[string]string{}}
	m := NewVpnManager(db, testLogger())
	m.dialer = func(string) (NodeAPI, error) { return fn, nil }
	return m, fn
}

func TestActivateAndExtend(t *testing.T) {
	m, fn := setupManager(t)
	ctx := context.Background()

	subID, err := m.Activate(ctx, 1, 1, 30, nil)
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	if len(fn.users) != 1 {
		t.Fatalf("user must be pushed to node, got %v", fn.users)
	}
	email := "sub-1@vpnelka"
	if _, ok := fn.users[email]; !ok {
		t.Fatalf("wrong email on node: %v", fn.users)
	}

	// extend в продлении активной подписки: юзер остаётся
	if err := m.Extend(ctx, subID, 30); err != nil {
		t.Fatalf("extend: %v", err)
	}
	s, _ := m.subs.Get(subID)
	want := time.Now().Truncate(time.Second).AddDate(0, 0, 30)
	if s.ExpiresAt.Before(want.Add(-time.Hour)) || s.ExpiresAt.After(want.Add(31*24*time.Hour)) {
		t.Fatalf("extend deadline wrong: %v", s.ExpiresAt)
	}
}

func TestExpiredStop(t *testing.T) {
	m, fn := setupManager(t)
	ctx := context.Background()

	subID, err := m.Activate(ctx, 1, 1, 1, nil)
	if err != nil {
		t.Fatalf("activate: %v", err)
	}
	// Подписка на 1 день ещё активна; сделаем её истёкшей принудительно:
	s, _ := m.subs.Get(subID)
	if err := m.subs.ExpireNowForTest(subID, s.ExpiresAt.Add(-25*time.Hour)); err != nil {
		t.Fatalf("expire: %v", err)
	}

	stopped, err := m.ExpiredStop(ctx)
	if err != nil {
		t.Fatalf("expired stop: %v", err)
	}
	if stopped != 1 {
		t.Fatalf("stopped=%d, want 1", stopped)
	}
	if len(fn.users) != 0 {
		t.Fatalf("user must be dropped from node, have %v", fn.users)
	}
	s2, _ := m.subs.Get(subID)
	if s2.Active {
		t.Fatal("subscription must be deactivated")
	}
}

func TestActivateNodeFailure(t *testing.T) {
	m, fn := setupManager(t)
	fn.fail = true
	ctx := context.Background()

	// Нода недоступна — подписка всё равно создаётся (раскатку повторит reconcile)
	subID, err := m.Activate(ctx, 1, 1, 30, nil)
	if err != nil {
		t.Fatalf("activate with failed node: %v", err)
	}
	s, _ := m.subs.Get(subID)
	if !s.Active {
		t.Fatal("must be active despite node failure")
	}
	if len(fn.users) != 0 {
		t.Fatal("nothing should be pushed on failed node")
	}
}

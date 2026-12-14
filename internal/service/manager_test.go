package service

import (
	"strings"
	"context"
	"testing"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
)

// fakeNode — управляемая фейковая нода для тестов менеджера.
type fakeNode struct {
	users   map[string]string // email -> uuid
	traffic map[string]int64  // email -> накопленные байты (сбрасываются при чтении)
	fail    bool
	calls   int
}

func (f *fakeNode) AddVLESSUser(_ context.Context, tag, email, uuid, flow string) error {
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

func (f *fakeNode) UserTraffic(_ context.Context, email string) (int64, error) {
	f.calls++
	if f.fail {
		return 0, errFake
	}
	n := f.traffic[email]
	f.traffic[email] = 0 // reset-семантика Xray
	return n, nil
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

	nodeID, err := db.Nodes.Create(&store.Node{Name: "n1", APIAddr: "fake:1", Host: "vpn.example.ru"})
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	inID, err := db.Inbounds.Create(&store.Inbound{NodeID: nodeID, Tag: "vless-in", Port: 443, Protocol: "vless"})
	if err != nil {
		t.Fatalf("inbound: %v", err)
	}
	_ = inID
	// нода без публичного host + инбаунд на ней (id=2)
	noHostID, err := db.Nodes.Create(&store.Node{Name: "no-host", APIAddr: "fake:2"})
	if err != nil {
		t.Fatalf("node2: %v", err)
	}
	if _, err := db.Inbounds.Create(&store.Inbound{NodeID: noHostID, Tag: "vless-2", Port: 443, Protocol: "vless"}); err != nil {
		t.Fatalf("inbound2: %v", err)
	}
	userID, err := db.Users.Create(&store.VpnUser{Note: "u"})
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	_ = userID

	fn := &fakeNode{users: map[string]string{}, traffic: map[string]int64{}}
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

func TestCollectTrafficAndLimit(t *testing.T) {
	m, fn := setupManager(t)
	ctx := context.Background()

	subID, err := m.Activate(ctx, 1, 1, 30, ptrInt64(1000))
	if err != nil {
		t.Fatal(err)
	}
	email := userEmail(subID)

	// Юзер нагенерил 600 байт — сбор должен записать их в БД и сбросить счётчик ноды.
	fn.traffic[email] = 600
	n, err := m.CollectTraffic(ctx)
	if err != nil || n != 1 {
		t.Fatalf("collect: n=%d err=%v", n, err)
	}
	s, _ := m.subs.Get(subID)
	if s.TrafficUsed != 600 {
		t.Fatalf("traffic_used=%d, want 600", s.TrafficUsed)
	}
	if len(fn.traffic) != 0 && fn.traffic[email] != 0 {
		t.Fatalf("node counter must be reset, have %d", fn.traffic[email])
	}

	// Ещё 500 байт: суммарно 1100 >= лимита 1000 → TrafficExceeded находит подписку.
	fn.traffic[email] = 500
	if _, err := m.CollectTraffic(ctx); err != nil {
		t.Fatal(err)
	}
	over, err := m.TrafficExceeded(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(over) != 1 || over[0].ID != subID {
		t.Fatalf("exceeded: %v", over)
	}

	// Стоп по лимиту: юзер снят с ноды, подписка неактивна.
	if err := m.Stop(ctx, subID); err != nil {
		t.Fatal(err)
	}
	if len(fn.users) != 0 {
		t.Fatalf("user must be dropped, have %v", fn.users)
	}
	if s, _ = m.subs.Get(subID); s.Active {
		t.Fatal("must be deactivated")
	}
}

func TestCollectTrafficSkipsZeroAndErrors(t *testing.T) {
	m, fn := setupManager(t)
	ctx := context.Background()

	if _, err := m.Activate(ctx, 1, 1, 30, nil); err != nil {
		t.Fatal(err)
	}
	// Нет трафика — collect проходит, ничего не пишет.
	n, err := m.CollectTraffic(ctx)
	if err != nil || n != 1 {
		t.Fatalf("collect zero-traffic: n=%d err=%v", n, err)
	}
	// Нода упала — collect не заваливается.
	fn.fail = true
	if _, err := m.CollectTraffic(ctx); err != nil {
		t.Fatalf("collect with failed node: %v", err)
	}
}

func ptrInt64(v int64) *int64 { return &v }

func TestActivateRefusesNodeWithoutHost(t *testing.T) {
	m, fn := setupManager(t)
	_, err := m.Activate(context.Background(), 1, 2, 30, nil)
	if err == nil || !strings.Contains(err.Error(), "host") {
		t.Fatalf("want host error, got %v", err)
	}
	if len(fn.users) != 0 {
		t.Fatal("nothing should be pushed")
	}
}

func TestMoveToInbound(t *testing.T) {
	m, fn := setupManager(t)
	ctx := context.Background()
	// инбаунд 2 без host должно отклонить
	if _, err := m.Activate(ctx, 1, 1, 30, nil); err != nil {
		t.Fatal(err)
	}
	subID := int64(1)
	if err := m.MoveToInbound(ctx, subID, 2); err == nil {
		t.Fatal("move to hostless node must fail")
	}
	fn.users = map[string]string{}
	if err := m.MoveToInbound(ctx, subID, 1); err != nil {
		t.Fatal(err)
	}
	// тот же инбаунд — no-op
	if n := len(fn.users); n != 0 {
		t.Fatalf("same inbound must be no-op, pushes=%d", n)
	}
}

func TestMoveToInboundSameIsNoop(t *testing.T) {
	m, fn := setupManager(t)
	ctx := context.Background()
	if _, err := m.Activate(ctx, 1, 1, 30, nil); err != nil {
		t.Fatal(err)
	}
	fn.users = map[string]string{}
	if err := m.MoveToInbound(ctx, 1, 1); err != nil {
		t.Fatal(err)
	}
	if len(fn.users) != 0 {
		t.Fatal("no-op move must not push")
	}
}

func TestPushCarriesInboundFlow(t *testing.T) {
	m, _ := setupManager(t)
	// фейковая нода запоминает flow инбаунда (reality+tcp без flow не работает)
	var gotFlow string
	m.SetDialer(func(string) (NodeAPI, error) { return &flowNode{flow: &gotFlow}, nil })
	inb, err := m.inb.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	inb.Flow = "xtls-rprx-vision"
	if err := m.pushUser(context.Background(), inb, 7, "uuid-7"); err != nil {
		t.Fatal(err)
	}
	if gotFlow != "xtls-rprx-vision" {
		t.Fatalf("flow=%q", gotFlow)
	}
}

type flowNode struct{ flow *string }

func (f *flowNode) AddVLESSUser(_ context.Context, _, _, _, flow string) error {
	*f.flow = flow
	return nil
}
func (f *flowNode) RemoveVLESSUser(context.Context, string, string) error { return nil }
func (f *flowNode) UserTraffic(context.Context, string) (int64, error)    { return 0, nil }
func (f *flowNode) Close() error                                          { return nil }

func TestExtendOrCreateReusesStoppedSubUUID(t *testing.T) {
	m, fn := setupManager(t)
	ctx := context.Background()
	subID, err := m.Activate(ctx, 1, 1, 30, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(ctx, subID); err != nil {
		t.Fatal(err)
	}
	old, _ := m.subs.Get(subID)

	// повторная выдача: та же подписка (тот же uuid), снова активна
	if err := m.ExtendOrCreate(ctx, 1, 1, 30); err != nil {
		t.Fatal(err)
	}
	s, _ := m.subs.Get(subID)
	if !s.Active || s.UUID != old.UUID {
		t.Fatalf("must reactivate same sub: active=%v uuid=%s", s.Active, s.UUID)
	}
	if len(fn.users) != 1 {
		t.Fatalf("user must be pushed back: %v", fn.users)
	}
}

func TestPickInboundLeastLoadedAndSkipsBroken(t *testing.T) {
	m, _ := setupManager(t)
	// инбаунд 1 на ноде с host; инбаунд 2 на ноде без host (непригоден)
	best, err := m.PickInbound()
	if err != nil {
		t.Fatal(err)
	}
	if best.ID != 1 {
		t.Fatalf("must pick healthy inbound 1, got %d", best.ID)
	}

	// нагружаем инбаунд 1 тремя активными подписками → следующий выбор всё равно 1
	// (единственный пригодный)
	for i := 0; i < 3; i++ {
		if _, err := m.Activate(context.Background(), 1, 1, 30, nil); err != nil {
			t.Fatal(err)
		}
	}
	if b2, err := m.PickInbound(); err != nil || b2.ID != 1 {
		t.Fatalf("got %v %v", b2, err)
	}
}

func TestPickInboundPrefersLighter(t *testing.T) {
	m, _ := setupManager(t)
	// делаем ноду 2 пригодной
	node2, _ := m.nodes.Get(2)
	node2.Host = "vpn2.example.ru"
	if err := m.nodes.Update(node2); err != nil {
		t.Fatal(err)
	}
	// нагружаем инбаунд 1
	for i := 0; i < 2; i++ {
		if _, err := m.Activate(context.Background(), 1, 1, 30, nil); err != nil {
			t.Fatal(err)
		}
	}
	best, err := m.PickInbound()
	if err != nil {
		t.Fatal(err)
	}
	if best.ID != 2 {
		t.Fatalf("must prefer empty inbound 2, got %d", best.ID)
	}
}

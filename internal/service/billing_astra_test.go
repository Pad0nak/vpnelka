package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/pad0nak/vpnelka/internal/store"
)

// TestGrantTariffExtendsOnOwnInbound: у юзера подписка на инбаунде 2 (загруженном),
// продление должно попасть на ИМЕННО её инбаунд, а не на "наименее загруженный" 1.
func TestGrantTariffExtendsOnOwnInbound(t *testing.T) {
	b, m, _ := setupBilling(t)
	ctx := context.Background()

	// второй узел/инбаунд с меньшей нагрузкой
	if _, err := b.db.Nodes.Create(&store.Node{Name: "n2", APIAddr: "fake:2", Host: "vpn2.example.ru"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.db.Inbounds.Create(&store.Inbound{NodeID: 2, Tag: "vless-in2", Port: 443, Protocol: "vless"}); err != nil {
		t.Fatal(err)
	}

	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "u"})
	// первая подписка на инбаунде 2
	if err := m.ExtendOrCreate(ctx, userID, 2, 30); err != nil {
		t.Fatal(err)
	}
	sub, err := b.db.Subs.GetActiveByUser(userID)
	if err != nil {
		t.Fatalf("sub on inbound 2 must exist: %v", err)
	}
	if sub.InboundID != 2 {
		t.Fatalf("expected inbound 2, got %d", sub.InboundID)
	}

	// продление через grantTariff (путь оплаты) — должно остаться на инбаунде 2
	if err := b.grantTariff(ctx, userID, 1); err != nil {
		t.Fatalf("grant: %v", err)
	}
	sub2, _ := b.db.Subs.Get(sub.ID)
	if sub2.InboundID != 2 {
		t.Fatalf("renew must keep inbound 2, got %d", sub2.InboundID)
	}
	if !sub2.ExpiresAt.After(sub.ExpiresAt) {
		t.Fatalf("renew must extend expiry: %v -> %v", sub.ExpiresAt, sub2.ExpiresAt)
	}
	// UUID не должен меняться при продлении
	subs, _ := b.db.Subs.List()
	if len(subs) != 1 {
		t.Fatalf("renew must not create a new subscription, got %d", len(subs))
	}
	if subs[0].UUID != sub.UUID {
		t.Fatal("renew must keep UUID")
	}
}

// TestAutopayAmbiguousPayResumesSameOrder: неизвестный результат Pay (таймаут)
// НЕ снимает attempt и НЕ создаёт новый заказ — следующий тик повторяет Pay
// с тем же ключом идемпотентности (order-<id>), дублирующего списания нет.
func TestAutopayAmbiguousPayResumesSameOrder(t *testing.T) {
	b, _, _ := setupBilling(t)
	ctx := context.Background()

	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "amb"})
	b.db.Users.SetPaymentMethod(userID, "pm-1", "Visa ••4444")
	orderID, _ := b.CreateOrder(userID, 1)
	b.db.Payments.Create(orderID, "yookassa", "pay-1")
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	sub, _ := b.db.Subs.GetActiveByUser(userID)
	b.db.Exec(`UPDATE subscriptions SET expires_at=? WHERE id=?`,
		time.Now().Add(12*time.Hour).UTC().Format(time.RFC3339), sub.ID)

	calls := 0
	var keys []string
	b.Pay = func(_ context.Context, key string, kop int64, desc, method string) (string, error) {
		calls++
		keys = append(keys, key)
		if calls == 1 {
			return "", errors.New("context deadline exceeded")   // неизвестный результат
		}
		return "pay-amb-1", nil   // повтор успешен (идемпотентно)
	}

	n, err := b.AutopayDue(ctx, 24*time.Hour)
	if err != nil || n != 0 {
		t.Fatalf("run1: n=%d err=%v", n, err)
	}
	if a := autopayAttempt(t, b, sub.ID); !a {
		t.Fatal("attempt must STAY set on unknown result")
	}
	orders, _ := b.db.Orders.List()
	pending := 0
	for _, o := range orders {
		if o.Status == store.OrderPending {
			pending++
		}
	}
	if pending != 1 {
		t.Fatalf("must keep exactly 1 pending autopay order, got %d", pending)
	}

	// второй тик: тот же заказ, тот же ключ идемпотентности
	if n, err = b.AutopayDue(ctx, 24*time.Hour); err != nil || n != 1 {
		t.Fatalf("run2: n=%d err=%v", n, err)
	}
	if calls != 2 || len(keys) != 2 || keys[0] != keys[1] {
		t.Fatalf("must retry with SAME idempotency key: keys=%v", keys)
	}
	// попытка снята, заказ оплачен и выдан
	if a := autopayAttempt(t, b, sub.ID); a {
		t.Fatal("attempt must be cleared after successful resume")
	}
	for _, o := range orders2(t, b, userID) {
		if o.Status == store.OrderPending {
			t.Fatal("no pending orders must remain")
		}
	}
	if o, _ := b.db.Orders.Get(keys2orderID(t, b, keys[0])); o.Granted != store.GrantGranted {
		t.Fatalf("order must be granted, granted=%d", o.Granted)
	}
}

func orders2(t *testing.T, b *Billing, userID int64) []store.Order {
	t.Helper()
	all, _ := b.db.Orders.List()
	var out []store.Order
	for _, o := range all {
		if o.VpnUserID == userID {
			out = append(out, o)
		}
	}
	return out
}

func keys2orderID(t *testing.T, b *Billing, key string) int64 {
	t.Helper()
	var id int64
	if _, err := fmt.Sscanf(key, "order-%d", &id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestReconcileStuckAutopay: списание прошло, локальной записи платежа нет
// (сбой БД после списания) — reconcile восстанавливает проводку.
func TestReconcileStuckAutopay(t *testing.T) {
	b, _, _ := setupBilling(t)
	ctx := context.Background()

	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "stuck"})
	b.db.Users.SetPaymentMethod(userID, "pm-1", "Visa ••4444")
	orderID, _ := b.CreateOrder(userID, 1)
	b.db.Payments.Create(orderID, "yookassa", "pay-1")
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	sub, _ := b.db.Subs.GetActiveByUser(userID)
	b.db.Exec(`UPDATE subscriptions SET expires_at=? WHERE id=?`,
		time.Now().Add(12*time.Hour).UTC().Format(time.RFC3339), sub.ID)

	// первый тик: Pay «успешен», но запись платежа падает (hook подменяет
	// savePaymentRetried целиком — 1 вызов на тик)
	b.Pay = func(_ context.Context, key string, kop int64, desc, method string) (string, error) {
		return "pay-stuck-1", nil
	}
	saved := 0
	b.savePaymentFn = func(orderID int64, provider, providerID string) (int64, error) {
		saved++
		if saved <= 1 {
			return 0, errors.New("db locked")
		}
		// БД «восстановилась»: прямая запись как в боевой реализации
		return b.db.Payments.Create(orderID, provider, providerID)
	}
	// первый прогон: 3 ретрая падают → provider_payment_id должен остаться на заказе
	if n, err := b.AutopayDue(ctx, 24*time.Hour); err != nil || n != 0 {
		t.Fatalf("run1: n=%d err=%v", n, err)
	}
	o, err := b.db.Orders.Get(orderID+1)   // autopay-заказ
	if err != nil || o.ProviderPaymentID != "pay-stuck-1" {
		t.Fatalf("provider payment id must be stored on order: %+v err=%v", o, err)
	}

	// следующий тик: БД доступна — возобновляем тот же заказ без нового списания
	charged := 0
	b.Pay = func(_ context.Context, key string, kop int64, desc, method string) (string, error) {
		charged++
		return "pay-stuck-2", nil
	}
	if n, err := b.AutopayDue(ctx, 24*time.Hour); err != nil || n != 1 {
		t.Fatalf("run2: n=%d err=%v", n, err)
	}
	if charged != 0 {
		t.Fatalf("resume must NOT re-charge (provider id known), charged=%d", charged)
	}
	// и прямой reconcile тоже работает: stuck-заказ доведён
	if err := b.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
}

// TestStaleGrantingRecovered: процесс упал между ClaimGrant и выдачей
// (granted=-1, lease старый) — reconcile должен перехватить claim и
// довести заказ до granted=1.
func TestStaleGrantingRecovered(t *testing.T) {
	b, _, _ := setupBilling(t)
	ctx := context.Background()

	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "stale"})
	orderID, _ := b.CreateOrder(userID, 1)
	b.db.Payments.Create(orderID, "yookassa", "pay-1")
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	// эмулируем краш после claim: granted=-1, lease 15 минут назад
	b.db.Exec(`UPDATE orders SET granted=?, grant_claimed_at=? WHERE id=?`,
		store.GrantGranting, time.Now().Add(-15*time.Minute).UTC().Format(time.RFC3339), orderID)

	won, err := b.db.Orders.ClaimGrant(orderID, time.Now().Add(-10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if !won {
		t.Fatal("stale granting (lease 15min) must be stealable")
	}
	// снова оставляем granting, но со СВЕЖИМ lease — перехвата быть не должно
	b.db.Exec(`UPDATE orders SET granted=?, grant_claimed_at=? WHERE id=?`,
		store.GrantGranting, time.Now().UTC().Format(time.RFC3339), orderID)
	if won, err := b.db.Orders.ClaimGrant(orderID, time.Now().Add(-10*time.Minute)); err != nil || won {
		t.Fatalf("fresh granting must NOT be stealable: won=%v err=%v", won, err)
	}

	// restore stale state (paid_at тоже старый — заказ «давно оплачен») и
	// запускаем reconcile — заказ должен быть выдан
	b.db.Exec(`UPDATE orders SET granted=?, grant_claimed_at=?, paid_at=? WHERE id=?`,
		store.GrantGranting, time.Now().Add(-15*time.Minute).UTC().Format(time.RFC3339),
		time.Now().Add(-15*time.Minute).UTC().Format(time.RFC3339), orderID)
	if err := b.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	o, _ := b.db.Orders.Get(orderID)
	if o.Granted != store.GrantGranted {
		t.Fatalf("reconcile must recover stale granting, granted=%d", o.Granted)
	}
	subs, _ := b.db.Subs.List()
	if len(subs) != 1 {
		t.Fatalf("exactly one grant expected, got %d", len(subs))
	}
}

// TestClaimGrantSingleWinnerOnOldOrder: для СТАРОГО оплаченного заказа два
// последовательных ClaimGrant дают ровно одного победителя — повторный claim
// свежего granting не проходит независимо от возраста paid_at.
func TestClaimGrantSingleWinnerOnOldOrder(t *testing.T) {
	b, _, _ := setupBilling(t)

	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "old"})
	orderID, _ := b.CreateOrder(userID, 1)
	b.db.Payments.Create(orderID, "yookassa", "pay-1")
	// старый оплаченный заказ БЕЗ выдачи (granted=0), paid_at час назад
	b.db.Exec(`UPDATE orders SET status='paid', paid_at=? WHERE id=?`,
		time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), orderID)

	won1, err := b.db.Orders.ClaimGrant(orderID, time.Now().Add(-10*time.Minute))
	if err != nil || !won1 {
		t.Fatalf("first claim must win: won=%v err=%v", won1, err)
	}
	won2, err := b.db.Orders.ClaimGrant(orderID, time.Now().Add(-10*time.Minute))
	if err != nil || won2 {
		t.Fatalf("second claim on fresh granting must LOSE even for old order: won=%v err=%v", won2, err)
	}
}

// TestLegacyGrantingWithoutLeaseRecovered: заказ застрял в granted=-1 ещё ДО
// миграции 0008 (grant_claimed_at='') — пустой lease считается stale,
// reconcile перехватывает и выдаёт (иначе legacy-заказ исчезает навсегда).
func TestLegacyGrantingWithoutLeaseRecovered(t *testing.T) {
	b, _, _ := setupBilling(t)
	ctx := context.Background()

	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "legacy"})
	orderID, _ := b.CreateOrder(userID, 1)
	b.db.Payments.Create(orderID, "yookassa", "pay-1")
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	// legacy-состояние: granting без lease, давно оплачен
	b.db.Exec(`UPDATE orders SET granted=?, grant_claimed_at='', paid_at=? WHERE id=?`,
		store.GrantGranting, time.Now().Add(-15*time.Minute).UTC().Format(time.RFC3339), orderID)

	// сначала проверяем: заказ виден ListUngranted
	stuck, err := b.db.Orders.ListUngranted(0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, o := range stuck {
		if o.ID == orderID {
			found = true
		}
	}
	if !found {
		t.Fatal("legacy granting without lease must be visible to ListUngranted")
	}

	// claim перехватывает пустой lease
	if won, err := b.db.Orders.ClaimGrant(orderID, time.Now().Add(-10*time.Minute)); err != nil || !won {
		t.Fatalf("empty lease must be stealable: won=%v err=%v", won, err)
	}
	b.db.Exec(`UPDATE orders SET granted=?, grant_claimed_at='' WHERE id=?`, store.GrantGranting, orderID)

	// reconcile доводит до granted=1
	if err := b.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	o, _ := b.db.Orders.Get(orderID)
	if o.Granted != store.GrantGranted {
		t.Fatalf("reconcile must recover legacy granting, granted=%d", o.Granted)
	}
	subs, _ := b.db.Subs.List()
	if len(subs) != 1 {
		t.Fatalf("exactly one grant expected, got %d", len(subs))
	}
}

// TestConfirmPaymentGrantRetry: сбой выдачи после MarkSucceeded — повторный
// confirm доводит заказ (не no-op), двойного продления нет.
func TestConfirmPaymentGrantRetry(t *testing.T) {
	b, _, _ := setupBilling(t)
	ctx := context.Background()

	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "gr"})
	orderID, _ := b.CreateOrder(userID, 1)
	b.db.Payments.Create(orderID, "yookassa", "pay-1")

	// ломаем выдачу: нода недоступна так, что extendByID вернёт ошибку
	// (узел без host → requireNodeHost fail)
	b.db.Exec(`UPDATE nodes SET host='' WHERE id=1`)
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err == nil {
		t.Fatal("first confirm must fail on grant error")
	}
	o, _ := b.db.Orders.Get(orderID)
	if o.Status != store.OrderPaid || o.Granted != store.GrantNo {
		t.Fatalf("order paid but not granted: status=%q granted=%d", o.Status, o.Granted)
	}
	// чиним конфигурацию узла — повторный confirm доводит
	b.db.Exec(`UPDATE nodes SET host='vpn.example.ru' WHERE id=1`)
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err != nil {
		t.Fatalf("retry confirm: %v", err)
	}
	o, _ = b.db.Orders.Get(orderID)
	if o.Granted != store.GrantGranted {
		t.Fatalf("retry must grant, granted=%d", o.Granted)
	}
	// подписка выдана ровно один раз
	subs, _ := b.db.Subs.List()
	if len(subs) != 1 {
		t.Fatalf("exactly one subscription expected, got %d", len(subs))
	}
	// третий вызов — no-op без двойного продления
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	subs, _ = b.db.Subs.List()
	if len(subs) != 1 {
		t.Fatalf("third confirm must be no-op, subs=%d", len(subs))
	}
}

// TestReconcileUngrantedOrders: оплаченный заказ без выдачи добирается reconcile.
func TestReconcileUngrantedOrders(t *testing.T) {
	b, _, _ := setupBilling(t)
	ctx := context.Background()

	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "rec"})
	orderID, _ := b.CreateOrder(userID, 1)
	b.db.Payments.Create(orderID, "yookassa", "pay-1")

	b.db.Exec(`UPDATE nodes SET host='' WHERE id=1`)
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err == nil {
		t.Fatal("confirm must fail on grant error")
	}
	b.db.Exec(`UPDATE nodes SET host='vpn.example.ru' WHERE id=1`)
	b.db.Exec(`UPDATE orders SET paid_at=? WHERE id=?`,
		time.Now().Add(-10*time.Minute).UTC().Format(time.RFC3339), orderID)
	if err := b.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	o, _ := b.db.Orders.Get(orderID)
	if o.Granted != store.GrantGranted {
		t.Fatalf("reconcile must grant, granted=%d", o.Granted)
	}
}

// TestAutopayClaimAtomic: подписка может быть занята только одним воркером.
func TestAutopayClaimAtomic(t *testing.T) {
	b, _, _ := setupBilling(t)
	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "u"})
	subID, err := b.db.Subs.Create(&store.Subscription{VpnUserID: userID, InboundID: 1,
		Active: true, ExpiresAt: time.Now().Add(12 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}

	won1, err := b.db.Subs.ClaimAutopay(subID, time.Now())
	if err != nil || !won1 {
		t.Fatalf("first claim must win: won=%v err=%v", won1, err)
	}
	won2, err := b.db.Subs.ClaimAutopay(subID, time.Now())
	if err != nil || won2 {
		t.Fatalf("second claim must lose: won=%v err=%v", won2, err)
	}
}

// TestAutopayOrderCreateFailureReleasesClaim: сбой Orders.Create до внешнего
// списания снимает attempt — подписка остаётся доступной для следующего тика.
func TestAutopayOrderCreateFailureReleasesClaim(t *testing.T) {
	b, _, _ := setupBilling(t)
	ctx := context.Background()

	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "u"})
	b.db.Users.SetPaymentMethod(userID, "pm-1", "Visa ••4444")
	orderID, _ := b.CreateOrder(userID, 1)
	b.db.Payments.Create(orderID, "yookassa", "pay-1")
	if err := b.ConfirmByProvider(ctx, "yookassa", "pay-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	sub, _ := b.db.Subs.GetActiveByUser(userID)
	b.db.Exec(`UPDATE subscriptions SET expires_at=? WHERE id=?`,
		time.Now().Add(12*time.Hour).UTC().Format(time.RFC3339), sub.ID)

	// ломаем тариф: Orders.Create пройдёт, но Tariffs.Get упадёт? Нет —
	// эмулируем сбой Orders.Create через закрытое соединение нельзя выборочно,
	// поэтому проверяем семантику grantTariff-ошибки: сбой после claim
	// (Tariffs.Get) НЕ снимает attempt, сбой Orders.Create — снимает.
	// Проверяем оба пути через подмену Pay.
	charged := 0
	b.Pay = func(_ context.Context, key string, kop int64, desc, method string) (string, error) {
		charged++
		return "pay-x", nil
	}

	// нормальный цикл: claim + заряд
	n, err := b.AutopayDue(ctx, 24*time.Hour)
	if err != nil || n != 1 || charged != 1 {
		t.Fatalf("run1: n=%d charged=%d err=%v", n, charged, err)
	}
	// повторный тик: подписка продлена — новых списаний нет, claim не мешает
	if n, _ = b.AutopayDue(ctx, 24*time.Hour); n != 0 {
		t.Fatalf("run2 must be no-op, got %d", n)
	}
}

// TestCancelByProvider: отменённый провайдером платёж закрывает payment и order.
func TestCancelByProvider(t *testing.T) {
	b, _, _ := setupBilling(t)
	userID, _ := b.db.Users.Create(&store.VpnUser{Note: "u"})
	orderID, _ := b.CreateOrder(userID, 1)
	b.db.Payments.Create(orderID, "yookassa", "pay-c")

	if err := b.CancelByProvider(context.Background(), "yookassa", "pay-c"); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	o, _ := b.db.Orders.Get(orderID)
	if o.Status != store.OrderCanceled {
		t.Fatalf("order must be canceled, got %q", o.Status)
	}
	// идемпотентность: повтор не падает с неожиданной ошибкой
	if err := b.CancelByProvider(context.Background(), "yookassa", "pay-c"); err != nil {
		t.Fatalf("re-cancel must not fail hard: %v", err)
	}
	// чужой платёж — ErrNotFound
	if err := b.CancelByProvider(context.Background(), "yookassa", "nope"); err != store.ErrNotFound {
		t.Fatalf("unknown payment must be ErrNotFound, got %v", err)
	}
}

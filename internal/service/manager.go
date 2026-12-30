package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/pad0nak/vpnelka/internal/links"
	"github.com/pad0nak/vpnelka/internal/store"
)

// VpnManager управляет раскаткой подписок на ноды.
type VpnManager struct {
	nodes  *store.NodeRepo
	inb    *store.InboundRepo
	subs   *store.SubscriptionRepo
	log    *slog.Logger
	dialer func(addr string) (NodeAPI, error)
}

// NodeAPI — то, что менеджер ждёт от ноды (для тестов подменяется).
type NodeAPI interface {
	AddVLESSUser(ctx context.Context, inboundTag, email, uuid, flow string) error
	RemoveVLESSUser(ctx context.Context, inboundTag, email string) error
	UserTraffic(ctx context.Context, email string) (int64, error)
	Close() error
}

func NewVpnManager(db *store.DB, log *slog.Logger) *VpnManager {
	return &VpnManager{
		nodes:  db.Nodes,
		inb:    db.Inbounds,
		subs:   db.Subs,
		log:    log,
		dialer: defaultDialer,
	}
}

// SetDialer подменяет конструктор нодовых клиентов (для тестов).
func (m *VpnManager) SetDialer(d func(addr string) (NodeAPI, error)) { m.dialer = d }

// userEmail — стабильный email пользователя Xray из подписки.
func userEmail(subID int64) string {
	return fmt.Sprintf("sub-%d@vpnelka", subID)
}

// Activate создаёт подписку в БД и раскатывает пользователя на ноду.
// Если нода недоступна — подписка создаётся в статусе active, а раскатка
// будет повторена фоновым воркером (reconcile).
// Несконфигурированная нода (пустой host) — ошибка до создания подписки:
// иначе юзер заплатит и получит нерабочую ссылку.
func (m *VpnManager) Activate(ctx context.Context, vpnUserID, inboundID int64, days int, trafficLimit *int64) (int64, error) {
	inb, err := m.inb.Get(inboundID)
	if err != nil {
		return 0, fmt.Errorf("inbound %d: %w", inboundID, err)
	}
	if err := m.requireNodeHost(inb); err != nil {
		return 0, err
	}
	uuid, err := store.NewUUID()
	if err != nil {
		return 0, err
	}
	id, err := m.subs.Create(&store.Subscription{
		VpnUserID:    vpnUserID,
		InboundID:    inboundID,
		UUID:         uuid,
		Active:       true,
		ExpiresAt:    time.Now().AddDate(0, 0, days),
		TrafficLimit: trafficLimit,
	})
	if err != nil {
		return 0, err
	}

	if err := m.pushUser(ctx, inb, id, uuid); err != nil {
		m.log.Warn("push user failed, will retry via reconcile", "sub", id, "err", err)
	}
	return id, nil
}

// Extend продлевает подписку; если подписка была деактивирована — заново раскатывает юзера.
func (m *VpnManager) Extend(ctx context.Context, subID int64, days int) error {
	s, err := m.subs.Get(subID)
	if err != nil {
		return err
	}
	inb, err := m.inb.Get(s.InboundID)
	if err != nil {
		return err
	}
	if err := m.requireNodeHost(inb); err != nil {
		return err
	}
	if err := m.subs.Extend(subID, days, time.Now()); err != nil {
		return err
	}
	// после продления подписка снова активна — гарантируем наличие юзера на ноде
	return m.pushUser(ctx, inb, s.ID, s.UUID)
}

// requireNodeHost — у ноды инбаунда должен быть публичный host,
// иначе юзер получит ссылку на localhost.
func (m *VpnManager) requireNodeHost(inb *store.Inbound) error {
	node, err := m.nodes.Get(inb.NodeID)
	if err != nil {
		return fmt.Errorf("node %d: %w", inb.NodeID, err)
	}
	if strings.TrimSpace(node.Host) == "" {
		return fmt.Errorf("у ноды %q не заполнен публичный адрес (host) — юзер получил бы нерабочую ссылку", node.Name)
	}
	if inb.Security == store.SecReality && !links.RealityLinkOK(inb) {
		return fmt.Errorf("у инбаунда %q не заданы public_key/sni для reality — клиент не подключится", inb.Tag)
	}
	return nil
}

// ExtendOrCreate выдаёт тариф пользователю: продлевает существующую активную
// подписку на инбаунде или создаёт новую (с раскаткой на ноду).
// Повторная выдача переиспользует UUID прошлой подписки (даже остановленной),
// чтобы у клиента не менялся конфиг.
func (m *VpnManager) ExtendOrCreate(ctx context.Context, vpnUserID, inboundID int64, days int) error {
	s, err := m.subs.GetActiveByUserInbound(vpnUserID, inboundID)
	if err != nil && err != store.ErrNotFound {
		return err
	}
	if err == store.ErrNotFound {
		// активной нет — берём последнюю (в т.ч. истёкшую/остановленную)
		s, err = m.subs.GetLatestByUserInbound(vpnUserID, inboundID)
		if err != nil && err != store.ErrNotFound {
			return err
		}
	}
	if s != nil {
		return m.extendByID(ctx, s.ID, days) // Extend заодно реактивирует
	}
	_, err = m.Activate(ctx, vpnUserID, inboundID, days, nil)
	return err
}

// extendByID продлевает подписку и переустанавливает юзера на ноде.
// Ошибки валидации/БД (нет подписки/инбаунда, нет host, некорректный reality,
// сбой Extend) возвращаются вызывающему коду: заказ нельзя считать исполненным.
// Мягко обрабатывается ТОЛЬКО недоступность node API после записи в БД —
// раскатку повторит reconcile.
func (m *VpnManager) extendByID(ctx context.Context, subID int64, days int) error {
	s, err := m.subs.Get(subID)
	if err != nil {
		return err
	}
	inb, err := m.inb.Get(s.InboundID)
	if err != nil {
		return err
	}
	if err := m.requireNodeHost(inb); err != nil {
		return err
	}
	if err := m.subs.Extend(subID, days, time.Now()); err != nil {
		return err
	}
	if err := m.pushUser(ctx, inb, subID, s.UUID); err != nil {
		// подписка в БД уже продлена, раскатку повторит reconcile
		m.log.Warn("extend push failed, will retry via reconcile", "sub", subID, "err", err)
	}
	return nil
}

// Reconcile чинит рассинхрон БД↔ноды: для каждой активной подписки гарантирует
// наличие юзера на ноде. Вызывается планировщиком; ошибки логируются, не фатальны.
func (m *VpnManager) Reconcile(ctx context.Context) (fixed int) {
	subs, err := m.allActive()
	if err != nil {
		m.log.Warn("reconcile: list subs", "err", err)
		return 0
	}
	for _, s := range subs {
		inb, err := m.inb.Get(s.InboundID)
		if err != nil {
			continue
		}
		if err := m.pushUser(ctx, inb, s.ID, s.UUID); err != nil {
			m.log.Warn("reconcile: push", "sub", s.ID, "err", err)
			continue
		}
		fixed++
	}
	return fixed
}

// allActive — активные подписки всех пользователей.
func (m *VpnManager) allActive() ([]store.Subscription, error) {
	return m.subs.ListActive()
}

// ExpiredStop деактивирует истёкшие подписки и снимает юзеров с нод.
func (m *VpnManager) ExpiredStop(ctx context.Context) (int, error) {
	expired, err := m.subs.ListExpired(time.Now())
	if err != nil {
		return 0, err
	}
	stopped := 0
	for _, s := range expired {
		if inb, err := m.inb.Get(s.InboundID); err == nil {
			if err := m.dropUser(ctx, inb, s.ID); err != nil {
				m.log.Warn("drop user failed", "sub", s.ID, "err", err)
			}
		}
		if err := m.subs.Deactivate(s.ID); err != nil {
			m.log.Warn("deactivate failed", "sub", s.ID, "err", err)
			continue
		}
		stopped++
	}
	return stopped, nil
}

// PickInbound выбирает инбаунд для новой подписки: среди пригодных
// (нода с публичным адресом, transport в порядке) — наименее загруженный
// по числу активных подписок.
func (m *VpnManager) PickInbound() (*store.Inbound, error) {
	inbounds, err := m.inb.ListAll()
	if err != nil {
		return nil, err
	}
	if len(inbounds) == 0 {
		return nil, fmt.Errorf("нет настроенных инбаундов")
	}
	active, err := m.subs.ListActive()
	if err != nil {
		return nil, err
	}
	load := make(map[int64]int, len(inbounds))
	for _, s := range active {
		load[s.InboundID]++
	}
	var best *store.Inbound
	bestLoad := -1
	for i := range inbounds {
		in := &inbounds[i]
		if err := m.requireNodeHost(in); err != nil {
			m.log.Warn("pick inbound: skip", "inbound", in.Tag, "err", err)
			continue
		}
		if l := load[in.ID]; best == nil || l < bestLoad {
			best, bestLoad = in, l
		}
	}
	if best == nil {
		return nil, fmt.Errorf("нет пригодных инбаундов (проверьте адрес ноды и транспорт)")
	}
	return best, nil
}

// MoveToInbound переносит подписку на другой инбаунд: снимает юзера со старой
// ноды и раскатывает на новой. UUID сохраняется (ссылка не меняется по uuid,
// но меняются host/порт/транспорт — клиенту нужен свежий конфиг).
func (m *VpnManager) MoveToInbound(ctx context.Context, subID, inboundID int64) error {
	s, err := m.subs.Get(subID)
	if err != nil {
		return err
	}
	if s.InboundID == inboundID {
		return nil
	}
	newInb, err := m.inb.Get(inboundID)
	if err != nil {
		return fmt.Errorf("inbound %d: %w", inboundID, err)
	}
	if err := m.requireNodeHost(newInb); err != nil {
		return err
	}
	if oldInb, err := m.inb.Get(s.InboundID); err == nil {
		if err := m.dropUser(ctx, oldInb, subID); err != nil {
			m.log.Warn("move: drop from old inbound", "sub", subID, "err", err)
		}
	}
	if err := m.subs.SetInbound(subID, inboundID); err != nil {
		return err
	}
	return m.pushUser(ctx, newInb, subID, s.UUID)
}

// Stop деактивирует подписку и снимает юзера с ноды (лимит трафика, админ и т.п.).
func (m *VpnManager) Stop(ctx context.Context, subID int64) error {
	s, err := m.subs.Get(subID)
	if err != nil {
		return err
	}
	inb, err := m.inb.Get(s.InboundID)
	if err == nil {
		if err := m.dropUser(ctx, inb, subID); err != nil {
			m.log.Warn("drop user failed", "sub", subID, "err", err)
		}
	}
	return m.subs.Deactivate(subID)
}

// pushUser идентемпотентно добавляет юзера на ноду.
// «User already exists» от Xray — успех (юзер уже раскатан).
func (m *VpnManager) pushUser(ctx context.Context, inb *store.Inbound, subID int64, uuid string) error {
	node, err := m.nodes.Get(inb.NodeID)
	if err != nil {
		return fmt.Errorf("node %d: %w", inb.NodeID, err)
	}
	c, err := m.dialer(node.APIAddr)
	if err != nil {
		return err
	}
	defer c.Close()
	err = c.AddVLESSUser(ctx, inb.Tag, userEmail(subID), uuid, inb.Flow)
	if err != nil && strings.Contains(err.Error(), "already exists") {
		return nil
	}
	return err
}

func (m *VpnManager) dropUser(ctx context.Context, inb *store.Inbound, subID int64) error {
	node, err := m.nodes.Get(inb.NodeID)
	if err != nil {
		return fmt.Errorf("node %d: %w", inb.NodeID, err)
	}
	c, err := m.dialer(node.APIAddr)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.RemoveVLESSUser(ctx, inb.Tag, userEmail(subID))
}

// CollectTraffic собирает с нод трафик активных подписок (сбросом счётчиков Xray)
// и накапливает его в БД. Возвращает число обработанных подписок.
func (m *VpnManager) CollectTraffic(ctx context.Context) (int, error) {
	subs, err := m.subs.ListActive()
	if err != nil {
		return 0, fmt.Errorf("list active subs: %w", err)
	}
	// Группируем по ноде, чтобы держать по одному соединению.
	byNode := make(map[int64][]store.Subscription)
	for _, s := range subs {
		inb, err := m.inb.Get(s.InboundID)
		if err != nil {
			continue
		}
		byNode[inb.NodeID] = append(byNode[inb.NodeID], s)
	}
	handled := 0
	for nodeID, list := range byNode {
		node, err := m.nodes.Get(nodeID)
		if err != nil {
			continue
		}
		c, err := m.dialer(node.APIAddr)
		if err != nil {
			m.log.Warn("traffic: dial node", "node", node.Name, "err", err)
			continue
		}
		for _, s := range list {
			delta, err := c.UserTraffic(ctx, userEmail(s.ID))
			if err != nil {
				m.log.Warn("traffic: query", "sub", s.ID, "err", err)
				continue
			}
			if delta == 0 {
				handled++
				continue
			}
			if err := m.subs.AddTraffic(s.ID, delta); err != nil {
				m.log.Warn("traffic: save", "sub", s.ID, "err", err)
				continue
			}
			handled++
		}
		c.Close()
	}
	return handled, nil
}

// TrafficExceeded — активные подписки, превысившие лимит (для автостопа).
func (m *VpnManager) TrafficExceeded(ctx context.Context) ([]store.Subscription, error) {
	subs, err := m.subs.ListActive()
	if err != nil {
		return nil, err
	}
	var out []store.Subscription
	for _, s := range subs {
		if s.TrafficLimit != nil && s.TrafficUsed >= *s.TrafficLimit {
			out = append(out, s)
		}
	}
	return out, nil
}

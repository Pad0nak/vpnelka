// Package vpn — управление Xray-нодами по gRPC API (HandlerService).
package vpn

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	command "github.com/xtls/xray-core/app/proxyman/command"
	statscmd "github.com/xtls/xray-core/app/stats/command"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/proxy/vless"
)

// Client — клиент gRPC API одной Xray-ноды.
type Client struct {
	conn    *grpc.ClientConn
	handler command.HandlerServiceClient
	stats   statscmd.StatsServiceClient
}

// NewClient подключается к Xray gRPC API (обычно dokodemo-door на 127.0.0.1:10085).
// Активная проверка связи происходит при первой операции.
func NewClient(addr string) (*Client, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("grpc dial %s: %w", addr, err)
	}
	return &Client{
		conn:    conn,
		handler: command.NewHandlerServiceClient(conn),
		stats:   statscmd.NewStatsServiceClient(conn),
	}, nil
}

func (c *Client) Close() error { return c.conn.Close() }

// AddVLESSUser добавляет VLESS-пользователя в инбаунд с указанным тегом.
// flow — транспортный flow инбаунда (напр. xtls-rprx-vision для reality+tcp);
// пустая строка — без flow.
func (c *Client) AddVLESSUser(ctx context.Context, inboundTag, email, uuid, flow string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	alter := &command.AddUserOperation{
		User: &protocol.User{
			Level: 0,
			Email: email,
			Account: serial.ToTypedMessage(&vless.Account{
				Id:   uuid,
				Flow: flow,
			}),
		},
	}
	_, err := c.handler.AlterInbound(ctx, &command.AlterInboundRequest{
		Tag:       inboundTag,
		Operation: serial.ToTypedMessage(alter),
	})
	if err != nil {
		return fmt.Errorf("add user %s: %w", email, err)
	}
	return nil
}

// RemoveVLESSUser удаляет пользователя из инбаунда по email.
func (c *Client) RemoveVLESSUser(ctx context.Context, inboundTag, email string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	alter := &command.RemoveUserOperation{Email: email}
	_, err := c.handler.AlterInbound(ctx, &command.AlterInboundRequest{
		Tag:       inboundTag,
		Operation: serial.ToTypedMessage(alter),
	})
	if err != nil {
		return fmt.Errorf("remove user %s: %w", email, err)
	}
	return nil
}

// UserTraffic возвращает суммарный uplink+downlink пользователя (байт) и сбрасывает счётчик.
// Xray считает счётчики лениво: до первого трафика юзера счётчика нет — это не ошибка,
// возвращается 0.
func (c *Client) UserTraffic(ctx context.Context, email string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	total := int64(0)
	for _, name := range []string{
		"user>>>" + email + ">>>traffic>>>uplink",
		"user>>>" + email + ">>>traffic>>>downlink",
	} {
		resp, err := c.stats.GetStats(ctx, &statscmd.GetStatsRequest{Name: name, Reset_: true})
		if err != nil {
			// NotFound — счётчик ещё не создан (трафика не было); не ошибка.
			continue
		}
		total += resp.Stat.Value
	}
	return total, nil
}

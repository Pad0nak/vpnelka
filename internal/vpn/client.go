// Package vpn — управление Xray-нодами по gRPC API (HandlerService).
package vpn

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	command "github.com/xtls/xray-core/app/proxyman/command"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/proxy/vless"
)

// Client — клиент gRPC API одной Xray-ноды.
type Client struct {
	conn    *grpc.ClientConn
	handler command.HandlerServiceClient
}

// NewClient подключается к Xray gRPC API (обычно dokodemo-door на 127.0.0.1:10085).
// Активная проверка связи происходит при первой операции.
func NewClient(addr string) (*Client, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("grpc dial %s: %w", addr, err)
	}
	return &Client{conn: conn, handler: command.NewHandlerServiceClient(conn)}, nil
}

func (c *Client) Close() error { return c.conn.Close() }

// AddVLESSUser добавляет VLESS-пользователя в инбаунд с указанным тегом.
func (c *Client) AddVLESSUser(ctx context.Context, inboundTag, email, uuid string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	alter := &command.AddUserOperation{
		User: &protocol.User{
			Level: 0,
			Email: email,
			Account: serial.ToTypedMessage(&vless.Account{
				Id: uuid,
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

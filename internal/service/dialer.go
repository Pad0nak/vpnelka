package service

import (
	"github.com/pad0nak/vpnelka/internal/vpn"
)

func defaultDialer(addr string) (NodeAPI, error) {
	return vpn.NewClient(addr)
}

package vpn

import (
	"net"
	"os"
	"time"
)

func writeFileErr(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

func netDialTimeout(network, addr string, timeout time.Duration) (net.Conn, error) {
	return net.DialTimeout(network, addr, timeout)
}

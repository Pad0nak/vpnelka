package vpn

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestLiveAddRemoveUser поднимает реальный Xray с gRPC API и проверяет Add/Remove.
// Требуется бинарник xray в PATH (пропускается, если нет).
func TestLiveAddRemoveUser(t *testing.T) {
	xrayPath, err := exec.LookPath("xray")
	if err != nil {
		t.Skip("xray not in PATH")
	}

	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	writeFile(t, cfg, `{
  "log": {"loglevel": "warning"},
  "api": {
    "tag": "api",
    "listen": "127.0.0.1:10085",
    "services": ["HandlerService", "StatsService"]
  },
  "inbounds": [
    {
      "listen": "127.0.0.1",
      "port": 10443,
      "protocol": "vless",
      "settings": {"clients": [], "decryption": "none"},
      "streamSettings": {"network": "tcp"},
      "tag": "vless-in"
    }
  ],
  "outbounds": [{"protocol": "freedom"}]
}`)

	cmd := exec.Command(xrayPath, "run", "-c", cfg)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start xray: %v", err)
	}
	// Неблокирующая остановка: Kill + Wait в отдельной горутине (Process.Wait может зависать).
	defer func() {
		_ = cmd.Process.Kill()
		done := make(chan struct{})
		go func() { _, _ = cmd.Process.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()

	// ждём открытия порта
	if !waitPort("127.0.0.1:10085", 5*time.Second) {
		t.Fatal("xray api port 10085 not open")
	}

	cl, err := NewClient("127.0.0.1:10085")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer cl.Close()

	ctx := context.Background()

	// Add
	if err := cl.AddVLESSUser(ctx, "vless-in", "test-user-1", "11111111-1111-4111-8111-111111111111", ""); err != nil {
		t.Fatalf("add user: %v", err)
	}
	// повторное добавление того же email должно дать ошибку
	if err := cl.AddVLESSUser(ctx, "vless-in", "test-user-1", "22222222-2222-4222-8222-222222222222", ""); err == nil {
		t.Fatal("duplicate email: expected error")
	}
	// добавление в несуществующий инбаунд — ошибка
	if err := cl.AddVLESSUser(ctx, "no-such-tag", "u2", "33333333-3333-4333-8333-333333333333", ""); err == nil {
		t.Fatal("unknown inbound: expected error")
	}
	// Remove
	if err := cl.RemoveVLESSUser(ctx, "vless-in", "test-user-1"); err != nil {
		t.Fatalf("remove user: %v", err)
	}
	// повторное удаление — ошибка
	if err := cl.RemoveVLESSUser(ctx, "vless-in", "test-user-1"); err == nil {
		t.Fatal("remove absent user: expected error")
	}
}

func writeFile(t *testing.T, path, content string) {
	if err := writeFileErr(path, content); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func waitPort(addr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if tryDial(addr) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

func tryDial(addr string) bool {
	conn, err := netDialTimeout("tcp", addr, 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

var _ = fmt.Sprintf

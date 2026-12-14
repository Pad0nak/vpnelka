package links

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestVLESSURL(t *testing.T) {
	u := VLESS{UUID: "11111111-1111-4111-8111-111111111111", Host: "vpn.example.ru", Port: 443, Name: "Node 1 — VPNelka"}.URL()
	want := "vless://11111111-1111-4111-8111-111111111111@vpn.example.ru:443?security=none&encryption=none#Node%201%20%E2%80%94%20VPNelka"
	if u != want {
		t.Fatalf("url:\n got %s\nwant %s", u, want)
	}
	if !strings.HasPrefix(u, "vless://") {
		t.Fatal("prefix")
	}
}

func TestSubscription(t *testing.T) {
	enc := Subscription([]string{"vless://a@b:1", "vless://c@d:2"})
	dec, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(dec) != "vless://a@b:1\nvless://c@d:2" {
		t.Fatalf("content: %q", dec)
	}
}

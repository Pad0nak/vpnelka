package links

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestVLESSURL(t *testing.T) {
	u := VLESS{UUID: "11111111-1111-4111-8111-111111111111", Host: "vpn.example.ru", Port: 443, Name: "Node 1 — VPNelka"}.URL()
	want := "vless://11111111-1111-4111-8111-111111111111@vpn.example.ru:443?encryption=none&type=tcp&security=none#Node%201%20%E2%80%94%20VPNelka"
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

func TestVLESSURLReality(t *testing.T) {
	_, pub, err := GenRealityKeys()
	if err != nil {
		t.Fatal(err)
	}
	u := VLESS{
		UUID: "22222222-2222-4222-8222-222222222222", Host: "vpn.example.ru", Port: 443,
		Name: "msk-1", Security: "reality", SNI: "www.microsoft.com",
		Fingerprint: "chrome", PublicKey: pub, ShortID: "ab", Flow: "xtls-rprx-vision",
	}.URL()
	for _, part := range []string{
		"security=reality", "sni=www.microsoft.com", "fp=chrome", "pbk=" + pub,
		"sid=ab", "flow=xtls-rprx-vision", "type=tcp",
	} {
		if !strings.Contains(u, part) {
			t.Fatalf("missing %q in %s", part, u)
		}
	}
}

func TestRealityKeysFormat(t *testing.T) {
	priv, pub, err := GenRealityKeys()
	if err != nil {
		t.Fatal(err)
	}
	if len(priv) != 43 || len(pub) != 43 {
		t.Fatalf("x25519 keys must be 43-char base64url: %q %q", priv, pub)
	}
	if priv == pub {
		t.Fatal("keys must differ")
	}
}

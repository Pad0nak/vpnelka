package links

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
)

// realityKeys генерирует пару ключей X25519 для reality в формате Xray
// (base64url без паддинга). Публичный ключ отдаётся клиентам (pbk),
// приватный вписывается в конфиг Xray на ноде.
func realityKeys() (priv, pub string, err error) {
	curve := ecdh.X25519()
	key, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(key.Bytes()),
		base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

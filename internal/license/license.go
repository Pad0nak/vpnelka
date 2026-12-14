// Package license — лицензионные ключи VPNelka.
//
// Схема: ключ = "v1.<expiry_unix>.<hmac_hex>", где hmac = HMAC-SHA256(secret, "v1.<expiry_unix>").
// Владелец (мы) генерит ключи командой `vpnelka license gen -until 2027-06-01`,
// продавец задаёт ключ + секрет в окружении. Подделать срок без секрета нельзя.
package license

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"
)

// State — состояние лицензии инсталляции.
type State string

const (
	StateActive State = "active"
	StateTrial  State = "trial" // ключ не задан
	StateExpired State = "expired"
	StateInvalid State = "invalid"
)

// KeyPrefix — префикс ключа.
const KeyPrefix = "v1."

// Generate создаёт ключ, действующий до until.
func Generate(secret string, until time.Time) string {
	payload := KeyPrefix + strconv.FormatInt(until.UTC().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

// Validate проверяет ключ и возвращает срок действия.
func Validate(key, secret string, now time.Time) (time.Time, error) {
	if len(key) <= len(KeyPrefix) || key[:len(KeyPrefix)] != KeyPrefix {
		return time.Time{}, fmt.Errorf("bad key format")
	}
	payload := key[len(KeyPrefix):]
	// payload = "<expiry>.<hex>"; отделяем сигнатуру
	idx := lastDot(payload)
	if idx < 0 {
		return time.Time{}, fmt.Errorf("bad key format")
	}
	expStr, sigPart := payload[:idx], payload[idx+1:]
	expUnix, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("bad expiry")
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(KeyPrefix + expStr))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sigPart), []byte(want)) {
		return time.Time{}, fmt.Errorf("bad signature")
	}

	expiry := time.Unix(expUnix, 0).UTC()
	if now.After(expiry) {
		return expiry, fmt.Errorf("expired %s", expiry.Format("2006-01-02"))
	}
	return expiry, nil
}

func lastDot(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '.' {
			return i
		}
	}
	return -1
}

// Check — сводная проверка для старта панели.
func Check(key, secret string, now time.Time) (State, time.Time) {
	if key == "" {
		return StateTrial, time.Time{}
	}
	expiry, err := Validate(key, secret, now)
	if err != nil {
		if expiry.IsZero() {
			return StateInvalid, time.Time{}
		}
		return StateExpired, expiry
	}
	return StateActive, expiry
}

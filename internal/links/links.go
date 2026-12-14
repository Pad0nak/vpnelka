// Package links — генерация клиентских ссылок подписок.
package links

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/pad0nak/vpnelka/internal/store"
)

// VLESS — параметры для vless://-ссылки.
type VLESS struct {
	UUID string
	Host string
	Port int
	Name string // отображаемое имя (фрагмент)
	// Транспорт: пустые значения дают совместимую raw+tcp ссылку без TLS.
	Network     string
	Security    string
	SNI         string
	Fingerprint string
	PublicKey   string
	ShortID     string
	Flow        string
}

// FromInbound заполняет транспортные поля из инбаунда.
func FromInbound(uuid, host, name string, in *store.Inbound) VLESS {
	return VLESS{
		UUID:        uuid,
		Host:        host,
		Port:        in.Port,
		Name:        name,
		Network:     in.Network,
		Security:    in.Security,
		SNI:         in.SNI,
		Fingerprint: in.Fingerprint,
		PublicKey:   in.PublicKey,
		ShortID:     in.ShortID,
		Flow:        in.Flow,
	}
}

// URL строит vless://-ссылку с параметрами транспорта.
func (v VLESS) URL() string {
	network := v.Network
	if network == "" {
		network = "tcp"
	}
	security := v.Security
	if security == "" {
		security = "none"
	}
	q := []string{"encryption=none", "type=" + network}
	if security == "none" {
		q = append(q, "security=none")
	} else {
		q = append(q, "security="+security)
	}
	if v.SNI != "" {
		q = append(q, "sni="+v.SNI)
	}
	if v.Fingerprint != "" {
		q = append(q, "fp="+v.Fingerprint)
	}
	if v.PublicKey != "" {
		q = append(q, "pbk="+v.PublicKey)
	}
	if v.ShortID != "" {
		q = append(q, "sid="+v.ShortID)
	}
	if v.Flow != "" {
		q = append(q, "flow="+v.Flow)
	}
	return fmt.Sprintf("vless://%s@%s:%d?%s#%s",
		v.UUID, v.Host, v.Port, strings.Join(q, "&"), urlEscape(v.Name))
}

// RealityLinkOK — готов ли инбаунд к выдаче reality-ссылки.
func RealityLinkOK(in *store.Inbound) bool {
	return in.PublicKey != "" && in.SNI != ""
}

// Subscription — base64-список vless-ссылок (стандартный формат подписок).
func Subscription(urls []string) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Join(urls, "\n")))
}

// urlEscape — экранирование фрагмента URL (RFC 3986 unreserved + UTF-8).
func urlEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.', r == '~':
			b.WriteRune(r)
		case r == ' ':
			b.WriteString("%20")
		default:
			// многобайтовые символы (—, кириллица) — по байтам UTF-8
			for _, by := range []byte(string(r)) {
				fmt.Fprintf(&b, "%%%02X", by)
			}
		}
	}
	return b.String()
}

// GenRealityKeys — пара x25519 (priv, pub) для reality в base64url.
func GenRealityKeys() (priv, pub string, err error) { return realityKeys() }

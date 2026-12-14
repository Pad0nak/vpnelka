// Package links — генерация клиентских ссылок подписок.
package links

import (
	"encoding/base64"
	"fmt"
	"strings"
)

// VLESS — параметры для vless://-ссылки.
type VLESS struct {
	UUID string
	Host string
	Port int
	Name string // отображаемое имя (фрагмент)
}

// URL строит vless://-ссылку (tcp+raw, без TLS-параметров — расширится потом).
func (v VLESS) URL() string {
	return fmt.Sprintf("vless://%s@%s:%d?security=none&encryption=none#%s",
		v.UUID, v.Host, v.Port, urlEscape(v.Name))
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

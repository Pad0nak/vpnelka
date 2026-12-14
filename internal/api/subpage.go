package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/pad0nak/vpnelka/internal/links"
	"github.com/pad0nak/vpnelka/internal/store"
	"github.com/skip2/go-qrcode"
)

// SubPage — публичная страница подписки: GET /s/{uuid}.
// Клиенты (Happ/v2rayNG) получают base64-список vless-ссылок,
// браузеры — человекочитаемую страницу со ссылкой.
type SubPage struct {
	db        *store.DB
	publicURL string // базовый публичный адрес панели (без / в конце)
}

func NewSubPage(db *store.DB, publicURL string) *SubPage {
	return &SubPage{db: db, publicURL: strings.TrimRight(publicURL, "/")}
}

func (sp *SubPage) Register(mux *http.ServeMux) {
	mux.Handle("GET /s/{uuid}", http.HandlerFunc(sp.serve))
	mux.Handle("GET /s/{uuid}/qr", http.HandlerFunc(sp.serveQR))
}

func (sp *SubPage) serve(w http.ResponseWriter, r *http.Request) {
	uuid := r.PathValue("uuid")

	// Подписка по UUID.
	var subID, vpnUserID, inboundID int64
	var active int
	var expiresStr string
	err := sp.db.QueryRow(`SELECT id, vpn_user_id, inbound_id, active, expires_at FROM subscriptions WHERE uuid=?`, uuid).
		Scan(&subID, &vpnUserID, &inboundID, &active, &expiresStr)
	if errors.Is(err, sql.ErrNoRows) {
		writeMsgPage(w, http.StatusNotFound, "Ссылка не найдена",
			"Проверьте, что ссылка скопирована целиком. Если подписки нет — оформите её в Telegram-боте командой /start.")
		return
	}
	if err != nil {
		http.Error(w, "db", http.StatusInternalServerError)
		return
	}
	expires, perr := parseDBTimeStr(expiresStr)
	if perr != nil {
		http.Error(w, "db time", http.StatusInternalServerError)
		return
	}
	if active == 0 || expires.Before(time.Now()) {
		writeMsgPage(w, http.StatusGone, "Подписка неактивна",
			"Срок подписки закончился. Продлите её в Telegram-боте: отправьте /start и выберите тариф — доступ вернётся сразу после оплаты.")
		return
	}

	// Инбаунд + нода → публичные параметры подключения.
	inb, err := sp.db.Inbounds.Get(inboundID)
	if err != nil {
		http.Error(w, "inbound", http.StatusInternalServerError)
		return
	}
	node, err := sp.db.Nodes.Get(inb.NodeID)
	if err != nil || node.Host == "" {
		writeMsgPage(w, http.StatusServiceUnavailable, "Сервер настраивается",
			"Подписка активна, но сервер ещё не готов. Загляните через несколько минут или напишите продавцу в Telegram.")
		return
	}

	if inb.Security == store.SecReality && !links.RealityLinkOK(inb) {
		writeMsgPage(w, http.StatusServiceUnavailable, "Сервер настраивается",
			"Подписка активна, но сервер ещё доготавливается. Загляните через несколько минут.")
		return
	}
	url := links.FromInbound(uuid, node.Host, node.Name+" — VPNelka", inb).URL()

	// Браузер → HTML, клиент → base64-подписка.
	accept := r.Header.Get("Accept")
	if strings.Contains(accept, "text/html") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		writeHTML(w, sp.publicURL+"/s/"+uuid, url, expires)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Profile-Title", "VPNelka")
	_, _ = w.Write([]byte(links.Subscription([]string{url})))
}

// serveQR — PNG QR-код с vless-ссылкой подписки (импорт в приложение с камеры
// второго устройства или со страницы).
func (sp *SubPage) serveQR(w http.ResponseWriter, r *http.Request) {
	url, code := sp.subURL(r.PathValue("uuid"))
	if url == "" {
		writeMsgPage(w, code, "Ссылка не найдена",
			"Проверьте, что ссылка скопирована целиком.")
		return
	}
	png, err := qrcode.Encode(url, qrcode.Medium, 256)
	if err != nil {
		http.Error(w, "qr", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(png)
}

// subURL — vless-ссылка активной подписки и HTTP-код ошибки, если не активна.
func (sp *SubPage) subURL(uuid string) (string, int) {
	var inboundID int64
	var active int
	var expiresStr string
	err := sp.db.QueryRow(`SELECT inbound_id, active, expires_at FROM subscriptions WHERE uuid=?`, uuid).
		Scan(&inboundID, &active, &expiresStr)
	if errors.Is(err, sql.ErrNoRows) {
		return "", http.StatusNotFound
	}
	if err != nil {
		return "", http.StatusInternalServerError
	}
	expires, perr := parseDBTimeStr(expiresStr)
	if perr != nil {
		return "", http.StatusInternalServerError
	}
	if active == 0 || expires.Before(time.Now()) {
		return "", http.StatusGone
	}
	inb, err := sp.db.Inbounds.Get(inboundID)
	if err != nil {
		return "", http.StatusInternalServerError
	}
	node, err := sp.db.Nodes.Get(inb.NodeID)
	if err != nil || node.Host == "" {
		return "", http.StatusServiceUnavailable
	}
	if inb.Security == store.SecReality && !links.RealityLinkOK(inb) {
		return "", http.StatusServiceUnavailable
	}
	return links.FromInbound(uuid, node.Host, node.Name+" — VPNelka", inb).URL(), http.StatusOK
}

func parseDBTimeStr(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.ParseInLocation("2006-01-02 15:04:05", s, time.UTC)
}

func writeHTML(w http.ResponseWriter, subURL, url string, expires time.Time) {
	page := `<!doctype html><html lang="ru"><head><meta charset="utf-8">
<title>VPNelka — подписка</title>
<style>body{font-family:sans-serif;max-width:32rem;margin:3rem auto;padding:0 1rem;color:#222}
code{background:#f2f2f2;padding:.15rem .4rem;border-radius:.3rem;word-break:break-all}</style></head><body>
<h1>VPNelka</h1>
<p>Подписка активна до <b>` + expires.Format("02.01.2006") + `</b>.</p>
<p>Импортируйте ссылку в приложение (Happ, v2rayNG, Streisand):</p>
<p><code>` + url + `</code></p>
<p>Либо добавьте <b>URL подписки</b> (обновляется автоматически при продлении):</p>
<p><code>` + subURL + `</code></p>
<p>Или отсканируйте QR-код другим устройством:</p>
<img src="` + subURL + `/qr" alt="QR-код" width="256" height="256"
     style="border:1px solid #ddd;border-radius:.5rem;padding:.5rem">
</body></html>`
	_, _ = w.Write([]byte(page))
}

// writeMsgPage — простая HTML-страница состояния (истекла подписка, нода не готова).
func writeMsgPage(w http.ResponseWriter, code int, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	page := `<!doctype html><html lang="ru"><head><meta charset="utf-8">
<title>VPNelka — ` + title + `</title>
<style>body{font-family:sans-serif;max-width:32rem;margin:3rem auto;padding:0 1rem;color:#222}</style>
</head><body><h1>` + title + `</h1><p>` + text + `</p></body></html>`
	_, _ = w.Write([]byte(page))
}

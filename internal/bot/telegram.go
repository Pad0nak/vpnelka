// Package bot — Telegram-бот VPNelka. Работает на чистом Long Polling API
// (без внешних зависимостей), обновления обрабатываются последовательно.
package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"
)

// Bot — минимальный клиент Telegram Bot API.
type Bot struct {
	token string
	base  string
	http  *http.Client
	log   *slog.Logger
}

func New(token string, log *slog.Logger) *Bot {
	return &Bot{
		token: token,
		base:  "https://api.telegram.org/bot" + token,
		http:  &http.Client{Timeout: 60 * time.Second},
		log:   log,
	}
}

// SetBase для тестов (фейковый сервер).
func (b *Bot) SetBase(u string) { b.base = u }

// Update — входящее обновление (сообщение или callback).
type Update struct {
	UpdateID int `json:"update_id"`
	Message  *struct {
		Chat struct {
			ID int64 `json:"id"`
		} `json:"chat"`
		Text string `json:"text"`
		From *struct {
			ID           int64  `json:"id"`
			Username     string `json:"username"`
			FirstName    string `json:"first_name"`
			LanguageCode string `json:"language_code"`
		} `json:"from"`
	} `json:"message"`
	CallbackQuery *struct {
		ID   string `json:"id"`
		From *struct {
			ID int64 `json:"id"`
		} `json:"from"`
		Data string `json:"data"`
	} `json:"callback_query"`
}

// SendMessage отправляет текст; inline-клавиатура опциональна.
func (b *Bot) SendMessage(ctx context.Context, chatID int64, text string, keyboard any) error {
	body := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	if keyboard != nil {
		body["reply_markup"] = keyboard
	}
	return b.call(ctx, "sendMessage", body, nil)
}

// AnswerCallback закрывает callback-нажатие (обязательно, иначе часы в UI).
func (b *Bot) AnswerCallback(ctx context.Context, id, text string) error {
	return b.call(ctx, "answerCallbackQuery", map[string]any{
		"callback_query_id": id,
		"text":              text,
	}, nil)
}

// GetUpdates — одно длинное-polling-обновление.
func (b *Bot) GetUpdates(ctx context.Context, offset int) ([]Update, error) {
	var result []Update
	err := b.call(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         50,
		"allowed_updates": []string{"message", "callback_query"},
	}, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (b *Bot) call(ctx context.Context, method string, body any, out any) error {
	var rdr io.Reader
	if body != nil {
		bb, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(bb)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+"/"+method, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var wrap struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Result      any    `json:"result"`
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return fmt.Errorf("tg %s: bad response: %w", method, err)
	}
	if !wrap.OK {
		return fmt.Errorf("tg %s: %d %s", method, resp.StatusCode, wrap.Description)
	}
	if out != nil && wrap.Result != nil {
		rb, _ := json.Marshal(wrap.Result)
		return json.Unmarshal(rb, out)
	}
	return nil
}

// Me — проверка токена при старте (getMe).
func (b *Bot) Me(ctx context.Context) (username string, err error) {
	var out struct {
		Username string `json:"username"`
	}
	if err := b.call(ctx, "getMe", nil, &out); err != nil {
		return "", err
	}
	return out.Username, nil
}

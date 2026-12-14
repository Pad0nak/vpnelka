package bot

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestPollingLoop(t *testing.T) {
	ft, h := setupBotWorld(t)
	ft.mu.Lock()
	b, _ := json.Marshal(msgUpdate("/start"))
	var u Update
	json.Unmarshal(b, &u)
	u.UpdateID = 1
	ft.updates = append(ft.updates, mustMap(b))
	ft.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	
	errCh := make(chan error, 1)
	go func() {
		err := h.Run(ctx)
		errCh <- err
	}()
	
go func() { for e := range errCh { t.Logf("Run err: %v", e) } }()
waitFor(t, 2*time.Second, func() bool {
		ft.mu.Lock(); defer ft.mu.Unlock()
		return len(ft.sent) > 0
	})
}
func mustMap(b []byte) map[string]any {
	var m map[string]any
	json.Unmarshal(b, &m)
	return m
}

func init() {
	// печатаем ошибки Run
	go func() {}()
}

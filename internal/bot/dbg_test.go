package bot

import (
	"context"
	"encoding/json"
	"testing"
)

func TestDebugGetUpdates(t *testing.T) {
	ft, b := newFakeTG(t)
	ft.mu.Lock()
	bb, _ := json.Marshal(msgUpdate("/start"))
	var m map[string]any
	json.Unmarshal(bb, &m)
	ft.updates = append(ft.updates, m)
	ft.mu.Unlock()
	ups, err := b.GetUpdates(context.Background(), 0)
	t.Logf("err=%v n=%d", err, len(ups))
	if len(ups) > 0 {
		t.Logf("update: %+v", ups[0])
		if ups[0].Message != nil {
			t.Logf("msg: text=%q from=%+v", ups[0].Message.Text, ups[0].Message.From)
		}
	}
}

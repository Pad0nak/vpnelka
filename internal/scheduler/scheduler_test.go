package scheduler

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/pad0nak/vpnelka/internal/service"
	"github.com/pad0nak/vpnelka/internal/store"
)

func TestSchedulerRunsTask(t *testing.T) {
	calls := make(chan struct{}, 10)
	s := New(testLogger(), Task{
		Name:     "tick",
		Interval: 50 * time.Millisecond,
		Run: func(ctx context.Context) { calls <- struct{}{} },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()

	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("task never ran")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop")
	}
}

func TestSchedulerPanicSafe(t *testing.T) {
	calls := make(chan struct{}, 10)
	s := New(testLogger(), Task{
		Name:     "panicker",
		Interval: 20 * time.Millisecond,
		Run: func(ctx context.Context) {
			calls <- struct{}{}
			panic("boom")
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	// после паники задача продолжает работать
	<-calls
	select {
	case <-calls:
	case <-time.After(2 * time.Second):
		t.Fatal("task stopped after panic")
	}
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// Компиляционная связка: планировщик + менеджер реально стыкуются.
var _ = func() bool {
	_ = service.NewVpnManager
	_ = store.ErrNotFound
	return true
}

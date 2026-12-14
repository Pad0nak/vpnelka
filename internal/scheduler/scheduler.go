// Package scheduler — периодические фоновые задачи панели.
package scheduler

import (
	"context"
	"log/slog"
	"time"
)

// Task — одна периодическая задача.
type Task struct {
	Name     string
	Interval time.Duration
	Run      func(ctx context.Context)
}

// Scheduler запускает задачи по таймеру и останавливается по ctx.
type Scheduler struct {
	tasks []Task
	log   *slog.Logger
}

func New(log *slog.Logger, tasks ...Task) *Scheduler {
	return &Scheduler{tasks: tasks, log: log}
}

// Run блокируется до отмены ctx.
func (s *Scheduler) Run(ctx context.Context) {
	for _, t := range s.tasks {
		go s.loop(ctx, t)
	}
	<-ctx.Done()
}

func (s *Scheduler) loop(ctx context.Context, t Task) {
	timer := time.NewTicker(t.Interval)
	defer timer.Stop()
	// первый прогон — сразу при старте
	s.safeRun(ctx, t)
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.safeRun(ctx, t)
		}
	}
}

func (s *Scheduler) safeRun(ctx context.Context, t Task) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("scheduler panic", "task", t.Name, "panic", r)
		}
	}()
	t.Run(ctx)
}

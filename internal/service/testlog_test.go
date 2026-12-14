package service

import "log/slog"

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(&nulWriter{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

type nulWriter struct{}

func (*nulWriter) Write(p []byte) (int, error) { return len(p), nil }

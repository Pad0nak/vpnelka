-- Учёт трафика по подпискам (счётчики Xray StatsService, кастование сессий).
ALTER TABLE subscriptions ADD COLUMN traffic_used_bytes INTEGER NOT NULL DEFAULT 0;

-- Отметка об отправленном напоминании о скором истечении подписки.
ALTER TABLE subscriptions ADD COLUMN expiry_notified_at TEXT;

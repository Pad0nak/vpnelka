-- Автопродление: сохранённый способ оплаты ЮKassa и флаг согласия.
ALTER TABLE vpn_users ADD COLUMN payment_method_id TEXT;
ALTER TABLE vpn_users ADD COLUMN payment_title TEXT;
ALTER TABLE vpn_users ADD COLUMN autopay INTEGER NOT NULL DEFAULT 1;
-- Отметка попытки автосписания, чтобы не списывать по кругу.
ALTER TABLE subscriptions ADD COLUMN autopay_attempt_at TEXT;

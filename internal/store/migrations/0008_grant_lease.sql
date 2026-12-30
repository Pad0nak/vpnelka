-- Lease-время claim выдачи подписки: paid_at — время оплаты, оно не годится
-- для определения застрявшего claim (старый заказ выглядит stale сразу).
ALTER TABLE orders ADD COLUMN grant_claimed_at TEXT NOT NULL DEFAULT '';

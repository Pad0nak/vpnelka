-- Проводка заказов: автоплатёжный заказ + идентификатор платежа провайдера
-- (durable-запоминание ДО записи в payments) + признак выданной подписки.
ALTER TABLE orders ADD COLUMN provider_payment_id TEXT NOT NULL DEFAULT '';
ALTER TABLE orders ADD COLUMN autopay INTEGER NOT NULL DEFAULT 0;
ALTER TABLE orders ADD COLUMN granted INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_orders_autopay_pending ON orders(autopay, status);
CREATE INDEX idx_orders_grant ON orders(status, granted);

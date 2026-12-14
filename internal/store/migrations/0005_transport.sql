-- Параметры транспорта инбаунда: как клиент должен подключаться.
-- security: none | tls | reality. Для reality обязательны public_key/sni/fingerprint/short_id.
ALTER TABLE inbounds ADD COLUMN security TEXT NOT NULL DEFAULT 'none';
ALTER TABLE inbounds ADD COLUMN sni TEXT;
ALTER TABLE inbounds ADD COLUMN fingerprint TEXT;
ALTER TABLE inbounds ADD COLUMN public_key TEXT;
ALTER TABLE inbounds ADD COLUMN short_id TEXT;
ALTER TABLE inbounds ADD COLUMN flow TEXT;
ALTER TABLE inbounds ADD COLUMN network TEXT NOT NULL DEFAULT 'tcp';

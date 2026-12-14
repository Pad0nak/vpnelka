-- Публичный адрес ноды для клиентских подключений (vless://user@host:port).
ALTER TABLE nodes ADD COLUMN host TEXT NOT NULL DEFAULT '';

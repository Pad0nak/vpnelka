-- Базовая схема VPNelka (M1).

CREATE TABLE nodes (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL UNIQUE,
    -- адрес gRPC API Xray-core на ноде
    api_addr    TEXT NOT NULL,
    remark      TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE inbounds (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    node_id     INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    tag         TEXT NOT NULL,           -- тег инбаунда в конфиге Xray
    port        INTEGER NOT NULL,
    protocol    TEXT NOT NULL DEFAULT 'vless',
    UNIQUE(node_id, tag)
);

-- Клиент VPN-сервиса (покупатель подписки).
CREATE TABLE vpn_users (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    telegram_id INTEGER UNIQUE,          -- кто купил через бота
    email       TEXT UNIQUE,             -- запасной идентификатор
    note        TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL DEFAULT (datetime('now'))
);

-- Подписка пользователя: привязана к инбаунду, имеет UUID и срок.
CREATE TABLE subscriptions (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    vpn_user_id INTEGER NOT NULL REFERENCES vpn_users(id) ON DELETE CASCADE,
    inbound_id  INTEGER NOT NULL REFERENCES inbounds(id),
    uuid        TEXT NOT NULL UNIQUE,    -- uuid клиента для vless
    active      INTEGER NOT NULL DEFAULT 1,
    expires_at  TEXT NOT NULL,
    traffic_limit_bytes INTEGER,         -- NULL = безлимит
    created_at  TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX idx_subs_expires ON subscriptions(expires_at);

CREATE TABLE tariffs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL,
    days        INTEGER NOT NULL,        -- длительность в днях
    price_kop   INTEGER NOT NULL,        -- цена в копейках
    active      INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE orders (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    vpn_user_id INTEGER NOT NULL REFERENCES vpn_users(id),
    tariff_id   INTEGER NOT NULL REFERENCES tariffs(id),
    status      TEXT NOT NULL DEFAULT 'pending',  -- pending|paid|failed|canceled
    amount_kop  INTEGER NOT NULL,
    created_at  TEXT NOT NULL DEFAULT (datetime('now')),
    paid_at     TEXT
);

CREATE TABLE payments (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    order_id    INTEGER NOT NULL REFERENCES orders(id),
    provider    TEXT NOT NULL,           -- yookassa|cryptobot|stars
    provider_id TEXT,                    -- id платежа у провайдера
    status      TEXT NOT NULL DEFAULT 'pending',
    created_at  TEXT NOT NULL DEFAULT (datetime('now')),
    confirmed_at TEXT,
    UNIQUE(provider, provider_id)
);

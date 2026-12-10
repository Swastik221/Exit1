-- Devices that receive push notifications, keyed by FCM/Expo push token.
CREATE TABLE devices (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    wallet      TEXT    NOT NULL,
    push_token  TEXT    NOT NULL UNIQUE,
    platform    TEXT    NOT NULL CHECK (platform IN ('android', 'ios')),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);
CREATE INDEX idx_devices_wallet ON devices (wallet);

-- Token metadata cache.
CREATE TABLE tokens (
    mint        TEXT    PRIMARY KEY,
    symbol      TEXT    NOT NULL DEFAULT '',
    name        TEXT    NOT NULL DEFAULT '',
    decimals    INTEGER,
    updated_at  INTEGER NOT NULL
);

-- Tokens each wallet wants monitored.
CREATE TABLE watchlist (
    wallet      TEXT    NOT NULL,
    mint        TEXT    NOT NULL,
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (wallet, mint)
);
CREATE INDEX idx_watchlist_mint ON watchlist (mint);

-- Point-in-time market observations used by the risk engine.
CREATE TABLE snapshots (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    mint              TEXT    NOT NULL,
    taken_at          INTEGER NOT NULL,
    price_usd         REAL,
    liquidity_usd     REAL,
    volume_24h_usd    REAL,
    top10_holder_pct  REAL,
    buys_1h           INTEGER,
    sells_1h          INTEGER
);
CREATE INDEX idx_snapshots_mint_time ON snapshots (mint, taken_at);

-- Risk alerts raised for a token.
CREATE TABLE alerts (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    mint        TEXT    NOT NULL,
    level       TEXT    NOT NULL CHECK (level IN ('low', 'elevated', 'high', 'critical')),
    reason      TEXT    NOT NULL,
    created_at  INTEGER NOT NULL
);
CREATE INDEX idx_alerts_mint_time ON alerts (mint, created_at);

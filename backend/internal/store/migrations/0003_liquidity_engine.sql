-- M3 liquidity engine.
-- The Phase 1 `snapshots` table was never written to; it is superseded by
-- pool_snapshots (one row per pool per observation) and kept only so this
-- migration is non-destructive.

CREATE TABLE pool_snapshots (
    id                   INTEGER PRIMARY KEY AUTOINCREMENT,
    mint                 TEXT    NOT NULL,
    pool_address         TEXT    NOT NULL,
    dex                  TEXT    NOT NULL DEFAULT '',
    base_mint            TEXT    NOT NULL DEFAULT '',
    quote_mint           TEXT    NOT NULL DEFAULT '',
    token_is_base        INTEGER NOT NULL,
    taken_at             INTEGER NOT NULL,          -- unix seconds (observation time)
    bucket               INTEGER NOT NULL,          -- taken_at / bucket size: dedupe key
    token_price_usd      REAL    NOT NULL,
    counter_price_usd    REAL    NOT NULL,
    reserve_usd          REAL    NOT NULL,
    token_reserve        REAL    NOT NULL,          -- estimated (value-balanced pool)
    counter_reserve      REAL    NOT NULL,          -- estimated (value-balanced pool)
    liquidity_units      REAL    NOT NULL,          -- constant-product invariant sqrt(x*y)
    fee_bps              INTEGER NOT NULL DEFAULT 0,
    volume_24h_usd       REAL,                      -- NULL = unknown
    buys_1h              INTEGER,
    sells_1h             INTEGER,
    -- price-adjusted liquidity change vs ~5m/15m/1h earlier for this pool (%), NULL = no comparable point
    liq_change_5m_pct    REAL,
    liq_change_15m_pct   REAL,
    liq_change_1h_pct    REAL,
    source               TEXT    NOT NULL,          -- coingecko_pro | geckoterminal_public | demo
    UNIQUE (mint, pool_address, bucket)
);
CREATE INDEX idx_pool_snapshots_mint_time ON pool_snapshots (mint, taken_at);
CREATE INDEX idx_pool_snapshots_time ON pool_snapshots (taken_at);

-- Latest computed intelligence per token (JSON of domain.Intelligence).
CREATE TABLE token_intel (
    mint          TEXT    PRIMARY KEY,
    computed_at   INTEGER NOT NULL,
    status        TEXT    NOT NULL,
    ice_thickness REAL,
    payload       TEXT    NOT NULL,
    last_error    TEXT    NOT NULL DEFAULT '',
    last_error_at INTEGER
);

-- Alert engine state, so cooldowns and streaks survive restarts.
CREATE TABLE alert_state (
    mint                   TEXT    PRIMARY KEY,
    level                  TEXT    NOT NULL DEFAULT '',
    last_alert_level       TEXT    NOT NULL DEFAULT '',
    last_alert_at          INTEGER,
    last_alert_withdrawal  REAL    NOT NULL DEFAULT 0,
    consecutive            INTEGER NOT NULL DEFAULT 0,
    updated_at             INTEGER NOT NULL
);

ALTER TABLE alerts ADD COLUMN source TEXT NOT NULL DEFAULT 'engine';
ALTER TABLE alerts ADD COLUMN kind TEXT NOT NULL DEFAULT '';
ALTER TABLE alerts ADD COLUMN measurements TEXT NOT NULL DEFAULT '{}';
ALTER TABLE alerts ADD COLUMN observed_at INTEGER;
UPDATE alerts SET source = 'demo' WHERE reason LIKE '[Demo]%';

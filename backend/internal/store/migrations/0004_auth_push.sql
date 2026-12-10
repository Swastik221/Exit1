-- M4: wallet authentication (SIWS) and push delivery ledger. Additive only.

-- Single-use sign-in challenges. The exact message is stored so the server
-- verifies signatures against what it issued, never against client input.
CREATE TABLE auth_nonces (
    nonce       TEXT    PRIMARY KEY,
    wallet      TEXT    NOT NULL,
    message     TEXT    NOT NULL,
    issued_at   INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL,
    used_at     INTEGER
);
CREATE INDEX idx_auth_nonces_wallet ON auth_nonces (wallet, expires_at);

-- Sessions: only the SHA-256 of the bearer token is stored.
CREATE TABLE auth_sessions (
    token_hash  TEXT    PRIMARY KEY,
    wallet      TEXT    NOT NULL,
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL,
    revoked_at  INTEGER
);
CREATE INDEX idx_auth_sessions_wallet ON auth_sessions (wallet);
CREATE INDEX idx_auth_sessions_expiry ON auth_sessions (expires_at);

-- One row per (alert, device): prevents duplicate pushes across retries and
-- restarts, and records delivery status without storing message payloads.
CREATE TABLE push_deliveries (
    alert_id     INTEGER NOT NULL,
    device_id    INTEGER NOT NULL,
    status       TEXT    NOT NULL CHECK (status IN ('pending', 'delivered', 'failed', 'pruned', 'simulated')),
    attempts     INTEGER NOT NULL DEFAULT 0,
    last_error   TEXT    NOT NULL DEFAULT '',
    updated_at   INTEGER NOT NULL,
    PRIMARY KEY (alert_id, device_id)
);

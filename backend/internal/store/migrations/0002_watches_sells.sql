-- Watches get a stable id so clients can DELETE /v1/watch/{watchId}.
-- Existing watchlist rows are preserved.
CREATE TABLE watches (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    wallet      TEXT    NOT NULL,
    mint        TEXT    NOT NULL,
    created_at  INTEGER NOT NULL,
    UNIQUE (wallet, mint)
);
INSERT INTO watches (wallet, mint, created_at)
    SELECT wallet, mint, created_at FROM watchlist ORDER BY created_at, mint;
DROP TABLE watchlist;
CREATE INDEX idx_watches_mint ON watches (mint);

-- Sells the user signed on-device and EXIT relayed to the network.
CREATE TABLE sells (
    signature    TEXT    PRIMARY KEY,
    wallet       TEXT    NOT NULL,
    quote_id     TEXT    NOT NULL,
    input_mint   TEXT    NOT NULL,
    output_mint  TEXT    NOT NULL,
    in_amount    TEXT    NOT NULL,
    out_amount   TEXT    NOT NULL,
    status       TEXT    NOT NULL CHECK (status IN ('submitted', 'confirmed', 'finalized', 'failed')),
    error        TEXT    NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);
CREATE INDEX idx_sells_wallet_time ON sells (wallet, created_at);

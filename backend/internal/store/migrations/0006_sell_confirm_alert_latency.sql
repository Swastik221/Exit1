-- Build spec data model, sells + alerts columns. Additive only.
--
-- sells: the wallet now signs AND sends (signAndSendTransactions); the backend
-- only records the signature, confirms it against RPC, records what actually
-- arrived, and an hour later re-prices the sold tokens to fill saved_usd.
--   source          'wallet' (wallet submitted, spec flow) | 'relay' (legacy: EXIT relayed)
--   alert_id        the alert the user acted on, when the sell started from one
--   slot            slot the transaction landed in
--   sold_tokens     UI amount of the input token that left the wallet (from the confirmed tx)
--   out_usdc        USDC that arrived in the wallet (from the confirmed tx)
--   reprice_due_at  confirmation time + 1 hour
--   value_later_usd sold_tokens x the token's price at reprice time
--   saved_usd       out_usdc - value_later_usd
ALTER TABLE sells ADD COLUMN source TEXT NOT NULL DEFAULT 'relay';
ALTER TABLE sells ADD COLUMN alert_id INTEGER;
ALTER TABLE sells ADD COLUMN slot INTEGER;
ALTER TABLE sells ADD COLUMN sold_tokens REAL;
ALTER TABLE sells ADD COLUMN out_usdc REAL;
ALTER TABLE sells ADD COLUMN reprice_due_at INTEGER;
ALTER TABLE sells ADD COLUMN value_later_usd REAL;
ALTER TABLE sells ADD COLUMN saved_usd REAL;
CREATE INDEX idx_sells_reprice ON sells (reprice_due_at) WHERE value_later_usd IS NULL;

-- alerts: what the rule saw, and the two timestamps the latency budget needs.
--   delivered_at  FCM accepted the message for at least one device
--   tapped_at     the user opened the alert (token detail fetched with ?alertId=)
ALTER TABLE alerts ADD COLUMN from_index REAL;
ALTER TABLE alerts ADD COLUMN to_index REAL;
ALTER TABLE alerts ADD COLUMN drop_pct REAL;
ALTER TABLE alerts ADD COLUMN delivered_at INTEGER;
ALTER TABLE alerts ADD COLUMN tapped_at INTEGER;

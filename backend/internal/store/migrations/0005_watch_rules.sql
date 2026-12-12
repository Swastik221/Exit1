-- Per-watch trigger rule (build spec "liquidity_drop") and its suppression state.
--   armed_at           no alert before this (created_at + 5 min)
--   floor_reserve_usd  total pool reserve seen at the first evaluation after the
--                      watch was made; watches under $1,000 never fire (NULL = not yet seen)
--   below_count        consecutive evaluations below the threshold (debounce)
--   reset_at           trailing max only considers samples at/after this time
--                      (moved forward on recovery and after each alert)
--   last_alert_at      cooldown anchor
ALTER TABLE watches ADD COLUMN rule_type TEXT NOT NULL DEFAULT 'liquidity_drop';
ALTER TABLE watches ADD COLUMN drop_pct REAL NOT NULL DEFAULT 25;
ALTER TABLE watches ADD COLUMN window_min INTEGER NOT NULL DEFAULT 60;
ALTER TABLE watches ADD COLUMN armed_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE watches ADD COLUMN floor_reserve_usd REAL;
ALTER TABLE watches ADD COLUMN below_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE watches ADD COLUMN reset_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE watches ADD COLUMN last_alert_at INTEGER NOT NULL DEFAULT 0;
UPDATE watches SET armed_at = created_at + 300;

-- Alerts raised by a watch rule are addressed to that watch's wallet only.
ALTER TABLE alerts ADD COLUMN watch_id INTEGER;
ALTER TABLE alerts ADD COLUMN wallet TEXT;
CREATE INDEX idx_alerts_wallet_time ON alerts (wallet, created_at);

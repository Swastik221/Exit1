# EXIT liquidity intelligence engine (M3)

> **About the formulas.** The repository contains no earlier written specification of the
> liquidity index, ice thickness, exit cost or alert rules; no file defines them. Every formula
> below is therefore a **documented proposal**. Each is chosen to be mathematically defensible,
> configurable and unit-tested. If a product spec exists elsewhere, reconcile it against this
> document. Each formula lives in exactly one function, listed in the right-hand column.

## Pipeline

```
CoinGecko (Pro, or the free GeckoTerminal API)          internal/coingecko   API client only: fetch, decode, retry, rate-limit
        │ raw pools (≤20 per token, by liquidity)
        ▼
market.Normalize / Ingestor                             internal/market      token side, invariant, contradictions, cache, coalescing
        │ observations (+ excluded pools with reasons)
        ▼
pool_snapshots (SQLite)                                 internal/store       1 row per pool per 5 s bucket (dedupe), per-pool 5m/15m/1h change
        │ history (≤75 min) + 24 h baseline
        ▼
intel.Compute → intel.Classify                          internal/intel       pure: aggregate, windows, exit cost, scores, status
        │ domain.Intelligence (stored in token_intel)
        ▼
alerting.Decide → alerting.Service.RaiseWith            internal/alerting    pure decision + persistence + push (FCM or simulated)
        │ alerts (+ measurements JSON) and alert_state
        ▼
GET /v1/token/{mint} → intelligence                     internal/httpapi
```

`internal/monitor` drives the loop: poll the watched tokens every `EXIT_POLL_INTERVAL`. Concurrency is bounded and there is a per-token in-flight guard. Every piece of state lives in SQLite, so a restart resumes with history, cooldowns and streaks intact.

## Data model

| Table | Purpose |
|---|---|
| `pool_snapshots` | One observation of one pool for one token. Columns: token and counter prices, reserve USD, estimated token/counter reserves, **liquidity units**, fee, volume, 1h buys/sells, per-pool 5m/15m/1h liquidity change, source. `UNIQUE(mint, pool_address, bucket)` with 5 s buckets makes inserts idempotent. Indexes: `(mint, taken_at)` and `(taken_at)`. |
| `token_intel` | The latest `Intelligence` JSON per token, plus the last ingestion error. The API reads this table. |
| `alert_state` | Per-token engine state: current level, last alert level, time and withdrawal, and deterioration streak. |
| `alerts` (+ columns) | `source` (`engine` or `demo`), `kind`, `measurements` JSON, and `observed_at`. |

Freshness is not a stored column. It is derived from `taken_at` relative to "now" whenever intelligence is computed, so it can never go out of date in storage.

## Formulas

Notation: for pool *i*, `R` = reserve in USD (both sides), `p_t` = token price, `p_c` = counter-asset price (SOL, USDC, ...).

### 1. Which side is the token (`market.Normalize`)
A pool lists a base and a quote token. If the watched mint is the **quote**, its price comes from `quote_token_price_usd`, and buy/sell counts are swapped. Buying the base token means selling ours. A live BONK pool (`bonk / Bonk`) has BONK as the quote; reading the base price there would be off by about 50×.

### 2. Liquidity units: separating price moves from liquidity removal
For a constant-product pool `x·y = k`, the value is balanced: `R = 2·x·p_t = 2·y·p_c`. Then

```
L = √(x·y) = R / (2·√(p_t · p_c))
```

**Swaps change price but not `L`** (apart from fees). **Adding or removing liquidity changes `L`.** Nominal USD liquidity, by contrast, falls on any price drop: in a CPMM `R ∝ √p_t`, so a 36% price drop lowers `R` by about 20% with no liquidity removed at all. All withdrawal figures below use `L`. Both the nominal USD change and the price change are reported next to them.

Estimated reserves: `x̂ = R/(2·p_t)` and `ŷ = R/(2·p_c)`.

### 3. Aggregate liquidity (`intel.Compute`)
- `liquidity.usd = Σ R_i` over pools in the latest observation that passed data checks. Pools are deduplicated by address, so each counts once.
- `tokenSideUsd = Σ R_i / 2`, the depth available to absorb sells.
- Price comes from the deepest included pool.

### 4. Window withdrawal (`windowChange`)
For each window `w ∈ {5m, 15m, 1h}`, take each pool's observation nearest to `now - w`, within a tolerance of `max(w/4, 90 s)`. Pool *i* has to be present both then and now:

```
withdrawal_w = Σ_i R_i(then) · (1 - L_i(now) / L_i(then))  /  Σ_i R_i(then)      [%]
coverage_w   = Σ_matched R_i(then) / Σ_all-then R_i(then)
```

This is value-weighted across pools; `L` units of different pools are never summed together, because they are in different units. A pool missing from the latest response is **not** treated as zero liquidity. It lowers `coverage` and is listed in `missingInLatest`. Windows with coverage below `0.5` are reported but cannot escalate the risk status.

### 5. Abnormal withdrawal
Baseline: the reserve-weighted aggregate 5-minute withdrawal for each observation over the past 24 h, excluding the current one.

```
z = (withdrawal_5m - mean) / max(stdev, 1 pp)
abnormal ⇔ z ≥ 3  ∧  withdrawal_5m ≥ 5%  ∧  samples ≥ 12
```

The 1 percentage-point floor stops a perfectly flat history from labelling tiny moves as abnormal.

### 6. Price versus liquidity (`priceVsLiquidity`)
This uses the longest window that has adequate coverage:

| Label | Condition |
|---|---|
| `liquidity_removed_with_price_drop` | withdrawal ≥ elevated threshold and price fell ≥ 5% |
| `liquidity_removed` | withdrawal ≥ elevated threshold |
| `price_decline_without_liquidity_removal` | price fell ≥ 15% and withdrawal is below the elevated threshold. **Status stays normal**, and the explanation says so. |
| `liquidity_added` | withdrawal ≤ -(elevated threshold) |
| `stable` | otherwise |

### 7. Exit cost and slippage (`ExitCost`)
Selling `V` USD with pool fee `f` into the combined token-side depth `D = tokenSideUsd`:

```
out      = V(1-f) · D / (D + V(1-f))
slippage = V(1-f) / (D + V(1-f))          (price impact)
cost%    = 1 - out / V                    (impact + fee)
```

For several CPMM pools at the same price, optimal split routing (what Jupiter does) behaves like one pool with the summed reserves, so the aggregate `D` is the right depth. The fee `f` is reserve-weighted over **all** included pools. A pool without a published fee tier counts as 25 bps, and `feeAssumed` is true when most of the depth has no published fee.

### 8. Safe exit size (`SafeExitUSD`)
The largest sell whose total cost is ≤ `c` (`EXIT_SAFE_EXIT_MAX_COST_PCT`, default 2%):

```
V* = D · (c - f) / ((1 - c)(1 - f))          (none if f ≥ c)
```

`safeExitTokens = V* / price`. This is only computed on fresh data.

### 9. Liquidity stability score (0-100)
```
stability = 100 · Π_w (1 - clamp(withdrawal_w / critical_w, 0, 1))   × 0.7 if abnormal
```
Windows with no data are skipped, and added liquidity counts as no penalty. Any window at its critical threshold drives the score to 0.

### 10. Ice thickness (0-100): EXIT's headline risk score
```
depth = clamp((log10 L_usd - log10 1,000) / (log10 1,000,000 - log10 1,000), 0, 1)
flow  = clamp(1 - 2·max(0, sells/(buys+sells) - 0.5), 0, 1)     (1h trades; omitted if unknown)
ice   = stability · (0.6·depth + 0.4·flow)                       (depth only if flow unknown)
```
Labels: **thick** ≥ 70, **firm** ≥ 40, **thin** ≥ 15, **cracking** < 15. Think of it as how thick the ice is under the position. Depth is log-scaled because $10k to $100k matters as much as $100k to $1M for exit risk. The weights 0.6 and 0.4 and the depth anchors are judgement calls, so treat them as tuning parameters.

## Risk classification (`intel.Classify`)

| Status | Rule | Alert level |
|---|---|---|
| `stale_data` (M4) | Latest observation older than `EXIT_STALE_AFTER` (5 m) | - (never alerts) |
| `insufficient_data` | No observation at all, or no usable pool | - (never alerts) |
| `critical` | Any window withdrawal ≥ critical threshold | `critical` |
| `significant` | Any window ≥ significant threshold | `high` |
| `elevated` | Any window ≥ elevated threshold, **or** an abnormal 5-minute withdrawal | `elevated` |
| `normal` | Otherwise, including price-only declines | - |

Default thresholds, in % of price-adjusted liquidity withdrawn:

| | 5m | 15m | 1h |
|---|---|---|---|
| elevated | 10 | 15 | 20 |
| significant | 20 | 30 | 40 |
| critical | 35 | 50 | 65 |

Every classification carries human `explanation[]` lines and machine-readable `signals[]`. Wording describes what was observed and never predicts an outcome.

## Confidence and data quality (M4)

`intelligence.dataQuality` states how far a result can be trusted. **It does not change the M3 formulas or thresholds.**

```
score       = coverage × history × consistency        (0 when data is not fresh)
coverage    = current liquidity / (current + last-known liquidity of pools missing from the latest fetch)
history     = 1.0 / 0.9 / 0.75 / 0.5   for 3 / 2 / 1 / 0 windows with coverage ≥ 0.5
consistency = 0.9 if any pool was excluded as contradictory or incomplete, else 1.0
confidence  = high ≥ 0.8 · medium ≥ 0.5 · low > 0 · none (stale or no data)
```

**How confidence affects classification (by design, minimally):**
- It **never lowers** a status. Hiding a real liquidity pull because data is partial would be the wrong failure mode for an exit tool.
- The only escalation guard is the M3 rule that windows below 50% coverage can't escalate.
- Confidence is shown in the explanation (medium or low), stored in alert `measurements` (`confidence`, `dataQualityScore`, `poolCoverage`), and appended to push text when it isn't high.
- **`major_pool_missing`**: when pools holding ≥ 25% of recently observed liquidity disappear from the latest data, EXIT says so explicitly. That could be a delisting, a drain or a data gap. The status is **not** escalated, because missing data is never counted as removed liquidity.

### Behaviour change M3 → M4: `stale_data`

| Situation | M3 status | M4 status |
|---|---|---|
| Last observation older than `EXIT_STALE_AFTER` | `insufficient_data` (signal `stale_data`) | **`stale_data`** |
| Never observed / no usable pool | `insufficient_data` | `insufficient_data` |

Both still never alert and never reset alert state. Tests assert the new behaviour and note the old one.

## Alert engine (`alerting.Decide`)

| Situation | Result |
|---|---|
| Level rises above the previous evaluation | Alert (`threshold_crossing`; `sudden_withdrawal` if only the 5m window breached) |
| Rises back to a level already alerted within its cooldown, with no material worsening | Suppressed (prevents flapping) |
| Same level, cooldown over, and max withdrawal ≥ last alerted + 10 pp | Alert (`repeated_deterioration`) |
| Same level otherwise | Suppressed |
| ≥ 5 consecutive evaluations with a 5m withdrawal ≥ 2%, while still "normal" | Elevated alert (`sustained_drain`) |
| Level falls | No alert; history kept for flapping control |
| `insufficient_data` | Never alerts, and does not reset state (unknown ≠ recovered) |

Cooldowns: elevated 60 m, high 30 m, critical 15 m. Each alert stores `measurements` (withdrawal and price change per window, liquidity, pool count, ice thickness, safe exit size, z-score, signals) and `observed_at`. The push body is a single measurement line plus liquidity and observation time.

**Demo:** `POST /v1/demo/start` replays a scripted liquidity pull on a synthetic token through this **same** pipeline. Its alerts are stored with `source = "demo"`, their reason starts with `[Demo] Simulated:`, and push titles start with `[Demo]`.

## Configuration

| Variable | Default | Notes |
|---|---|---|
| `COINGECKO_API_KEY` | - | Set it for CoinGecko Pro (production). Unset means the free GeckoTerminal API, **development only**. |
| `COINGECKO_RATE_PER_MIN` | 10 public / 250 pro | Client-side budget. A 429 pauses **all** callers (Retry-After, or 30 s). |
| `EXIT_MONITOR_ENABLED` | `true` | Background polling. |
| `EXIT_POLL_INTERVAL` | `60s` (min 10s) | Matches the upstream cache (`max-age` 30-60 s). |
| `EXIT_MONITOR_CONCURRENCY` | `2` | Tokens polled in parallel. |
| `EXIT_STALE_AFTER` | `5m` | Older data means `insufficient_data`. |
| `EXIT_SNAPSHOT_RETENTION` | `72h` (min 24h) | The 24 h baseline needs ≥ 24 h. |
| `EXIT_RISK_ELEVATED` / `_SIGNIFICANT` / `_CRITICAL` | `10,15,20` / `20,30,40` / `35,50,65` | Comma-separated `5m,15m,1h`. Must increase across levels. |
| `EXIT_SAFE_EXIT_MAX_COST_PCT` | `2` | Cost budget for the safe exit size. |

**Request budget:** requests per minute = watched tokens × 60 / poll interval. The monitor logs a warning when this exceeds `COINGECKO_RATE_PER_MIN`. With the free API at 10/min and a 60 s interval, that is about **10 tokens**. CoinGecko Pro at 250/min allows about 250.

## Data limitations

- **CPMM model.** The invariant, the estimated reserves and the exit-cost formulas assume constant-product pools. Concentrated-liquidity pools (Orca Whirlpool, Raydium CLMM, Meteora DLMM) only approximate this. Liquidity outside the active range does not absorb sells, so near large ranges the exit cost may be **underestimated**. Use a Jupiter quote for the binding number (the sell flow already does).
- **Top 20 pools only.** This is the first page, ordered by liquidity; long-tail pools beyond it are ignored.
- **Data latency and freshness.** Upstream data is cached for 30-60 s, so a withdrawal shows up within roughly one to two poll intervals. Observation time is when EXIT fetched the data, not the on-chain slot. In the M3 live run, consecutive polls sometimes returned **identical** upstream values (cache hits). `freshness` therefore measures fetch age, which can understate true data age by up to about 60 s.
- **Reserves are estimates.** They assume a value-balanced pool. Token reserves are not read from vault accounts.
- **Free-API rate limits are stricter than documented.** In the M3 live run, HTTP 429 arrived after about 6 calls in under a minute, with no `Retry-After` header.
- **Fees.** Parsed from pool names when present (`... 0.25%`), otherwise assumed to be 25 bps.

## Performance (measured)

From `EXIT_PERF=1 go test -run Perf -v ./internal/store`, with 1.44 M rows (50 tokens × 20 pools × 24 h at 60 s):

| Operation | Rows | Time |
|---|---|---|
| Insert (batched transaction) | 1.44 M | 20-31 s total |
| `PoolHistory` (75 min, one token) | 1,500 | 4.6-8.5 ms |
| `Withdrawal5mBaseline` (24 h, one token) | 1,440 | 46-65 ms |
| One prune batch (write-lock hold) | 5,000 | ~240 ms |
| Storage | - | 190 bytes/row (274 MB) |

Sizing: rows per day = tokens × pools (≤20) × 1,440. At 50 tokens with 72 h retention, that is about 4.3 M rows, roughly 820 MB. Pruning runs hourly in 5,000-row batches so it never blocks the API. Memory use is small: the ingestor caches one normalized fetch per token, and each evaluation loads at most about 75 minutes of history for one token. `TestLiquidityQueriesUseIndexes` asserts that every hot query uses an index.

## Operations

```bash
cd backend
go test -race ./...                                       # all unit + pipeline integration tests
EXIT_LIVE_TESTS=1 go test -run Live -v ./internal/coingecko   # live public API smoke test
EXIT_PERF=1 go test -run Perf -v ./internal/store             # SQLite load test (~300 MB temp disk)
go run ./cmd/exitd                                        # API + monitor
curl -s localhost:8080/healthz                            # market mode, engine, push mode
curl -s "localhost:8080/v1/token/<mint>" | jq .intelligence
sqlite3 data/exit.db "select mint, count(*), max(datetime(taken_at,'unixepoch')) from pool_snapshots group by mint"
sqlite3 data/exit.db "select mint, status, ice_thickness, last_error from token_intel"
```

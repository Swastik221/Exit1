# Execution accuracy: Jupiter quotes vs EXIT's model (M4)

**Rule: the Jupiter quote is the authoritative execution estimate.** EXIT's constant-product model (`intel.ExitCost`) is context for monitoring; it never decides what the user receives. Every quote is labelled an estimate. If the market moves past the slippage limit, the transaction **fails** rather than return less than `minOutAmount`.

## What a sell quote returns

`POST /v1/sell/quote` returns the M2 fields plus:

| Field | Meaning |
|---|---|
| `quotedAt`, `expiresAt` | When EXIT received the quote, and the end of its server-side validity (`EXIT_QUOTE_TTL`, 60 s; the app re-quotes at 45 s) |
| `contextSlot` | The Solana slot Jupiter quoted at |
| `routes[]` | Each hop: venue `label`, `ammKey`, `percent`, in/out amounts, and fee if Jupiter reports it |
| `assessment.inputUsd`, `outputUsd` | Both legs valued with **Jupiter's Price API** (same source, so the comparison is consistent) |
| `assessment.quotedCostPct` | `1 - outputUsd / inputUsd`, the executable cost (impact, fees and price-source spread) |
| `assessment.priceImpactPct` | Jupiter's reported impact |
| `assessment.engineCostPct`, `divergencePct` | EXIT's model for the same USD size, and `quoted - model` in percentage points |
| `assessment.warnings[]`, `requiresAcknowledgement` | See below |
| `disclaimer` | "Executable quote ... not a guaranteed price ..." |

### Safety margins (configurable proposals)

| Warning | Trigger | Needs acknowledgement |
|---|---|---|
| `high_price_impact` | impact ≥ `EXIT_QUOTE_IMPACT_WARN_PCT` (5) | no |
| `extreme_price_impact` | impact ≥ `EXIT_QUOTE_IMPACT_ACK_PCT` (15) | **yes** |
| `high_exit_cost` | quoted cost ≥ `EXIT_QUOTE_COST_ACK_PCT` (15) | **yes** |
| `model_underestimate` | quoted cost - model ≥ `EXIT_QUOTE_MODEL_MARGIN_PCT` (2 pp) | no |
| `liquidity_risk` | token classified significant or critical | no |
| `market_data_unavailable` | EXIT intelligence stale or missing | no |
| `prices_unavailable` | can't value the quote in USD | no |

When acknowledgement is required, the app keeps the confirm button disabled until the user taps "I understand these warnings"; the wallet then still shows its own signing prompt, so there are always two explicit user actions. In the spec flow the unsigned transaction is part of the quote response, so this gate is the app's. The legacy relay route `POST /v1/sell/transaction` also enforces it server-side (**409 `acknowledgement_required`** until `acknowledgeWarnings: true`).

Failures: no route or untradable token → **422 `no_route`**; Jupiter timeout or 5xx → **502 `upstream_failure`**; an expired or reused quote → **410 `quote_expired`**. None of them produce a transaction.

## Live comparison: representative results

`EXIT_LIVE_TESTS=1 go test -run LiveJupiter -v ./internal/execution` sells into USDC. It uses **quotes only**: nothing is built, signed or sent. Two runs on 10 Dec 2026:

| Token | Size | EXIT model | Jupiter cost (= impact) | Difference | Route (2nd run) |
|---|---|---|---|---|---|
| BONK | $100 | 0.28% | 0.008-0.23% | -0.05 to -0.27 pp | Scorch, BisonFi |
| BONK | $1k | 0.55% | 0.09-0.32% | -0.24 to -0.47 pp | Meteora DLMM |
| BONK | $10k | 3.19% | 0.52-0.59% | -2.6 to -2.7 pp | DLMM, Whirlpool, BisonFi, Scorch |
| BONK | $100k | 23.5% | 4.2% | **-19.3 pp** | DLMM, Whirlpool, BisonFi, Scorch |
| WIF | $100 | 0.26% | 0.23-0.40% | -0.02 to +0.15 pp | Raydium, DLMM |
| WIF | $1k | 0.31% | 0.45-0.55% | +0.15 to +0.24 pp | Raydium, BisonFi |
| WIF | $10k | 0.81% | 0.95-1.03% | +0.14 to +0.22 pp | Raydium, Whirlpool, BisonFi |
| WIF | $100k | 5.6% | 6.0-6.1% | +0.39 to +0.46 pp | Raydium, BisonFi, Deriverse |

**Findings:**
1. **The error runs both ways.** For BONK the model *overestimates* cost by up to 19 percentage points. Jupiter reaches venues that GeckoTerminal's top-20 pool list omits (Scorch, BisonFi, Deriverse). Jupiter's Price API reports about $5.5M BONK liquidity versus the $0.65M EXIT sums. For WIF the model *underestimates* by about 0.1-0.5 pp (concentrated-liquidity ranges and fees).
2. Small trades ($100-$1k) are within about 0.5 pp either way.
3. Mocked concentrated-liquidity tests show the opposite risk too: thin liquidity outside the active range makes large sells much more expensive than the model predicts (+49 pp at $100k in the fixture). That is why the quote, not the model, decides.

## Why a pool model and a routed quote differ
- **Coverage:** the model sees ≤ 20 pools from one data provider; Jupiter routes across all venues it indexes, including "prop AMMs" with no public pool list.
- **Liquidity shape:** CPMM assumes liquidity spread evenly over all prices. CLMM and DLMM pools concentrate it near the current price, which is deeper for small trades and thinner beyond the range.
- **Routing:** Jupiter splits orders and goes multi-hop (token → SOL → USDC). The model treats all depth as one pool at one price.
- **Fees:** the model uses a reserve-weighted fee (unknown pools count as 25 bps); Jupiter quotes embed actual venue fees.
- **Timing:** the quote and the model's snapshot are taken at different moments (`quotedAt`/`contextSlot` vs `freshness.lastObservedAt`).
- **Price source:** costs are measured against Jupiter's USD prices; a gap between those and the top pool's price shows up as cost.

So the model's `exit.estimates` and `safeExitUsd` (M3) stay useful as a **monitoring signal**, for example "how fast is exit depth shrinking", but they are not execution prices. The token-detail card labels them as estimates.

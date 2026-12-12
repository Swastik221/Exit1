# EXIT backend API (v1)

Base URL: `EXPO_PUBLIC_EXIT_API_URL` (dev: `http://10.0.2.2:8080` from the Android emulator).

Source of truth: `backend/internal/domain` + `backend/internal/httpapi`.
Mobile mirror: `mobile/src/lib/api/types.ts` and `mobile/src/lib/api/exit-api.ts`. Change both together.

## Conventions

- JSON in and out. Unknown request fields are rejected (`400 invalid_request`).
- Token amounts are **base-unit integers as strings** (u64-safe), e.g. `"1000000"`.
- Addresses are base58 Solana public keys, validated server-side.
- Every response carries an `X-Request-ID` header.
- Every error has the same shape:

```json
{ "error": { "code": "invalid_request", "message": "wallet: invalid Solana address" } }
```

| code | HTTP | meaning |
|---|---|---|
| `invalid_request` | 400 | validation failed |
| `not_found` | 404 | unknown route or resource |
| `quote_expired` | 410 | quote / built transaction unknown, expired, already used, or owned by another wallet |
| `transaction_rejected` | 422 | submitted transaction is not exactly what EXIT built, or not validly signed by the wallet |
| `upstream_failure` | 502 | Jupiter / CoinGecko / Solana RPC failed |
| `not_configured` | 503 / 403 | an integration is not configured (RPC), or demo mode is disabled |
| `internal_error` | 500 | unexpected; details logged server-side only |

## Authentication (M4)

Wallet-scoped routes require `Authorization: Bearer <token>` from Sign-In With Solana (full model in [security.md](security.md)). The wallet is taken from the session; a client-supplied `wallet` (body, path or query) is optional and must match it.

| Method | Path | Body | Response |
|---|---|---|---|
| POST | `/v1/auth/challenge` | `{wallet}` | `{nonce, message, issuedAt, expiresAt, domain, uri, chainId}`. Sign `message` exactly. |
| POST | `/v1/auth/verify` | `{wallet, nonce, signature}` (base58 ed25519 over the message bytes) | `{token, wallet, expiresAt}` |
| GET | `/v1/auth/session` | - | `{wallet, expiresAt}` |
| POST | `/v1/auth/logout` | - | `204` |
| DELETE | `/v1/device` | `{pushToken}` | `204` (unregister your own token) |

`/v1/auth/challenge` and `/v1/auth/verify` are rate-limited per client IP (429 `rate_limited` with `Retry-After`).

New error codes: `unauthorized` (401), `forbidden` (403, wallet mismatch), `rate_limited` (429), `no_route` (422, no Jupiter route or untradable), `acknowledgement_required` (409, quote warnings not acknowledged).

## Endpoints

### Spec routes

| Spec | Implemented as | Body / query | Response |
|---|---|---|---|
| - | `GET /healthz` | - | `{status, version, time, database, push: "fcm"\|"simulated", market: "coingecko_pro"\|"geckoterminal_public", engine, demo}` |
| `POST /device` | `POST /v1/device` | `{pubkey, fcmToken, platform?}` (default `android`; legacy `wallet`/`pushToken` accepted) | `204` (upsert by token) |
| `GET /wallet/{pubkey}/holdings` | `GET /v1/wallet/{pubkey}/holdings` | - | `{wallet, asOf, positions: Holding[], items (same list, legacy name), attribution, demoLabel?}`. Each holding: `balanceRaw` (= `amount`), `decimals`, `uiAmount`, `watched`/`watchId`, and position analytics `priceUsd`, `valueUsd`, `thickness` (0..100), `exitCostPct {at25, at50, atFull}`, `safeSizeUsd` (null when market data is unavailable). Sorted thinnest ice first. NFTs are skipped. First-look market lookups are capped per request (rate limits) and fill in on refetch. |
| `GET /token/{mint}` | `GET /v1/token/{mint}` | `?wallet=` optional; `?alertId=` records the notification tap (`alerts.tapped_at`, first tap wins) | `TokenDetail`: metadata, `priceUsd`, `safeSizeUsd`, verdict `rows[] {key, label, value, severity, field}`, `pools[] {dex, address, reserveUsd}`, `attribution`, **`intelligence`** (M3), legacy `market` + `marketStatus`, latest `risk`, `alerts`, `watch`, `demo`, `demoLabel?` |
| `POST /watch` | `POST /v1/watch` | `{pubkey, mint, rule?: {type: "liquidity_drop", dropPct: 5..90 (25), windowMin: 5..240 (60)}}` (legacy `wallet` accepted) | `201 Watch` new, `200 Watch` existing (rule updated). Carries `watchId` (= `id`), `rule` and `armedAt`. |
| `DELETE /watch/{watchId}` | `DELETE /v1/watch/{watchId}` | `?wallet=` **required** | `204` / `404` if not owned by that wallet |
| `GET /wallet/{pubkey}/watches` | `GET /v1/wallet/{pubkey}/watches` | - | `{items: Watch[]}` |
| `POST /sell/quote` | `POST /v1/sell/quote` | `{pubkey, mint, amountRaw, alertId?}` (legacy `wallet`, `inputMint`, `amount`, `outputMint`, `slippageBps` accepted; conflicting aliases are a 400) | `SellQuote`: `quoteId`, `outUsdc`, `priceImpactPct`, `slippageBps` + `slippageReason`, `routeLabel`, **`unsignedTxBase64`** (built at tap time, user is fee payer), `lastValidBlockHeight`, `expiresAt` (`EXIT_QUOTE_TTL`, 60s), plus `quotedAt`, `contextSlot`, `routes[]`, `assessment`, `disclaimer`. See [execution.md](execution.md). |
| `POST /sell/submit` | `POST /v1/sell/submit` | `{quoteId, signature, pubkey}` | `202 Sell` (`source: "wallet"`). Idempotent for the same wallet; 409 if the signature belongs to another wallet; 410 if the quote is unknown or more than 10 minutes past expiry. |
| `GET /sell/{signature}` | `GET /v1/sell/{signature}` | - | `Sell`: `status` (`submitted`, `confirmed`, `finalized`, `failed`), `confirmed`, `slot`, `soldTokens`, `outUsdc`, `repriceDueAt`, `valueLaterUsd`, `savedUsd`, `alertId` |
| `POST /demo/start` | `POST /v1/demo/start` | `{pubkey}` (legacy `wallet`) | `202 {runId, mint, symbol, label, watch, pushMode, steps}`. `label` is the mandatory disclosure banner. |

### Extra routes

| Route | Why |
|---|---|
| `GET /v1/wallet/{pubkey}/alerts?limit=1..200` | Alert feed for the Monitor screen (newest first). |
| `POST /v1/sell/transaction`, and `POST /v1/sell/submit` with `{wallet, quoteId, signedTransactionBase64}` | Earlier relay flow (sign-only wallets): the backend broadcasts a signed transaction whose message is byte-identical to the one it built. Kept for compatibility; the app uses the spec flow. |

### Deprecated Phase 1 aliases (kept for one milestone, then removed)

| Old | Now |
|---|---|
| `POST /v1/devices` | `POST /v1/device` |
| `GET/POST /v1/wallets/{pubkey}/watchlist`, `DELETE .../watchlist/{mint}` | `/v1/wallet/{pubkey}/watches`, `POST /v1/watch`, `DELETE /v1/watch/{id}` |
| `GET /v1/wallets/{pubkey}/alerts` | `GET /v1/wallet/{pubkey}/alerts` |
| `POST /v1/exit/quote`, `POST /v1/exit/transaction` | `POST /v1/sell/quote`, `POST /v1/sell/transaction` |

## Token detail and liquidity intelligence (M3)

`GET /v1/token/{mint}` returns the latest stored intelligence for the token. If it is missing or older than 2 × `EXIT_POLL_INTERVAL`, the token is refreshed **on demand** (bounded at 8 s). The verdict rows (token info and pools) are fetched in parallel, once per mint however many requests ask, and the response waits at most 9 s for them; a slower first look (the keyless API allows about 10 calls a minute) keeps filling the cache, so the app's next refetch shows the rows. If that fails, the last known result is returned with its `freshness`, or `intelligence: null` with `marketStatus: "unavailable"` if there has never been data. Formulas: [intelligence.md](intelligence.md).

| Need | Field |
|---|---|
| Current liquidity | `intelligence.liquidity.usd`, `.tokenSideUsd`, `.poolCount`, `.priceUsd` |
| Liquidity trend | `intelligence.trend[]`: per window `withdrawalPct` (price-adjusted), `nominalChangePct`, `priceChangePct`, `coverage` |
| Risk classification | `intelligence.classification.status` (`normal`, `elevated`, `significant`, `critical`, `insufficient_data`, and `stale_data` from M4), `.level`, `.signals[]` |
| Explanation | `intelligence.classification.explanation[]` |
| Ice thickness | `intelligence.iceThickness` (0-100), `.iceLabel`, `.stabilityScore` |
| Estimated exit cost | `intelligence.exit.estimates[]` (`sizeUsd`, `slippagePct`, `costPct`, `costUsd`), `.feeBps` |
| Safe exit size | `intelligence.exit.safeExitUsd`, `.safeExitTokens`, `.maxCostPct` |
| Latest alerts | `alerts[]`, `risk` |
| Data freshness | `intelligence.freshness.status` (`fresh`, `stale`, `missing`), `.lastObservedAt`, `.ageSeconds` |
| Data quality | `intelligence.dataQuality` (M4: `confidence` high/medium/low/none, `score`, `poolCoverage`, `windowsAvailable`, `reasons[]`), `intelligence.liquidity.excludedPools[]`, `.missingInLatest[]`, `intelligence.abnormalWithdrawal` |

Values that cannot be computed are `null`, never a fabricated `0`. **Compatibility:** `market` and `marketStatus` keep their M2 shape and are now derived from the intelligence. `marketStatus` is `ok`, `no_pools`, `unavailable` (stale or missing), or `not_configured` (engine off).

### Alert fields (M3)

`Alert` gained `source` (`engine` or `demo`), `kind` (`threshold_crossing`, `sudden_withdrawal`, `repeated_deterioration`, `sustained_drain`), `measurements` (a JSON object of the values the alert was based on) and `observedAt`. These are additive; existing fields are unchanged.

## Intentional deviations from the original spec

1. **`/v1` prefix** on every route, so the API can evolve without breaking installed apps.
2. **Legacy field names are still accepted** next to the spec names (`wallet` for `pubkey`, `pushToken` for `fcmToken`, and so on), so older builds keep working.
3. **`DELETE /v1/watch/{id}` requires `?wallet=`**, which must own the watch. This is not authentication (see limitations).
4. **`GET /v1/wallet/{pubkey}/alerts`** was added for the alert feed.

## Sell flow and signing guarantees

1. `POST /v1/sell/quote` (when the sheet opens, or on "Get live quote"): the backend fetches a Jupiter quote **and builds the unsigned swap transaction at the same moment** (user as fee payer, automatic priority fee capped at 0.001 SOL). It returns the summary, `unsignedTxBase64` and an opaque `quoteId` bound to the wallet, valid for `EXIT_QUOTE_TTL` (60s). The app shows a countdown and silently re-quotes at 45 seconds, well inside the blockhash lifetime.
2. The app shows the summary: you sell, you receive, minimum received, modelled vs live-route cost, slippage and why, route. If the quote carries warnings that need acknowledgement (extreme impact or cost), the confirm button stays disabled until the user taps "I understand these warnings". In this flow the gate is enforced in the app: the transaction is already in the quote response, so the backend cannot block it.
3. **The user taps "Get off the ice".** Nothing reaches the wallet before this tap.
4. On-device, `verifyUnsignedExitTransaction` checks the following and fails closed:
   - The transaction is valid legacy/v0 with no trailing bytes.
   - The user's wallet is the fee payer and the **only** signer.
   - No signatures are present.
   - It does not use a durable nonce.
   - It has not expired: the current block height comes from the app's own RPC (`EXPO_PUBLIC_SOLANA_RPC_URL`), not from the backend.
5. The wallet (Seeker Connect or Mobile Wallet Adapter) shows its **own** approval UI, signs on-device and **sends** (`signAndSendTransactions`, with the quote's `contextSlot` as `minContextSlot`). The backend never holds the signed transaction.
6. `POST /v1/sell/submit {quoteId, signature, pubkey}` records the sell (202). If this call fails, the swap has still happened; the app says so and links the explorer.
7. The backend confirms in the background (`getSignatureStatuses`, then `getTransaction`):
   - a transaction whose fee payer is not this wallet is marked `failed` and never settles;
   - an on-chain error marks it `failed`;
   - otherwise `soldTokens` and `outUsdc` come from the wallet's pre/post token balances (what actually moved, not the quote), and a reprice is scheduled for one hour later.
8. One hour later the backend prices the sold tokens again: `valueLaterUsd = soldTokens x price`, `savedUsd = outUsdc - valueLaterUsd`. `GET /v1/sell/{signature}` returns all of it.

## Trigger rule (the one that ships)

`liquidity_drop`: every poll the backend sums `reserve_in_usd / sqrt(price_usd)` over the token's pools (the liquidity index; see README) and fires when it falls below `trailing_max(windowMin) x (1 - dropPct/100)`. Suppression, per watch:

- **Debounce:** two consecutive polls below the threshold.
- **Cooldown:** at most one alert per watch per 15 minutes.
- **Arming:** no alert within 5 minutes of creating the watch.
- **Floor:** tokens whose total reserve was under $1,000 when first observed after the watch was made never fire.
- **Recovery:** back above the threshold resets the trailing max; so does an alert, so the next alert needs a further drop.

The alert goes only to the devices of the wallet that owns the watch. The token-wide risk engine (M3) still classifies for the UI but no longer pushes.

Polling: watched tokens are deduplicated by mint. Thin tokens (ice below 40) are polled every `EXIT_POLL_INTERVAL` (20s), others about once a minute.

## Push payload contract

The FCM HTTP v1 message is Android high priority and carries a `notification` (title/body) plus `data`:

```json
{ "type": "risk_alert", "mint": "<base58>", "alertId": "42", "level": "critical",
  "watchId": "7", "dropPct": "41.0", "thicknessBefore": "88", "thicknessAfter": "12", "demo": "1" }
```

`thicknessBefore`/`thicknessAfter` are present when the position could be valued; `demo` only for demo replays. Title: `The ice is cracking under $SYMBOL`. Body: `Liquidity down 41% in 20 minutes. Your exit cost: 3% → 21%.`

It is sent on the Android channel `exit-risk-alerts`. The app validates the payload (`notification-routing.ts`) and opens `/token/[mint]?alertId=...`.

## Alert latency fields

`alerts` records `from_index`, `to_index` and `drop_pct` (what the rule saw), `created_at` (fired), `delivered_at` (first successful FCM send) and `tapped_at` (first open via `?alertId=`). Fired-to-tap is therefore measurable per alert. `go run ./cmd/pushlatency -wallet <pubkey> -n 10` sends test pushes to a wallet's registered devices and prints the send times, for measuring delivery to a locked phone.

## Known gaps

- Rate limiting covers the auth endpoints only (per IP, in-memory, per instance).
- Holdings are not paginated; a busy wallet returned 3,152 token accounts in testing.
- Market data: verified live against CoinGecko's free GeckoTerminal API (same JSON as the Pro on-chain API). The Pro endpoint itself is unverified because there's no key yet.

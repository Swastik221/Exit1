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
| GET | `/v1/auth/session` | – | `{wallet, expiresAt}` |
| POST | `/v1/auth/logout` | – | `204` |
| DELETE | `/v1/device` | `{pushToken}` | `204` (unregister your own token) |

`/v1/auth/challenge` and `/v1/auth/verify` are rate-limited per client IP (429 `rate_limited` with `Retry-After`).

New error codes: `unauthorized` (401), `forbidden` (403, wallet mismatch), `rate_limited` (429), `no_route` (422, no Jupiter route or untradable), `acknowledgement_required` (409, quote warnings not acknowledged).

## Endpoints

### Spec routes

| Spec | Implemented as | Body / query | Response |
|---|---|---|---|
| — | `GET /healthz` | – | `{status, version, time, database, push: "fcm"\|"simulated", market: "coingecko_pro"\|"geckoterminal_public", engine, demo}` |
| `POST /device` | `POST /v1/device` | `{wallet, pushToken, platform}` | `Device` (upsert by pushToken) |
| `GET /wallet/{pubkey}/holdings` | `GET /v1/wallet/{pubkey}/holdings` | – | `{wallet, items: Holding[]}` (non-zero SPL + Token-2022 balances; `watchId` set if watched) |
| `GET /token/{mint}` | `GET /v1/token/{mint}` | `?wallet=` optional | `TokenDetail`: metadata, **`intelligence`** (M3), legacy `market` + `marketStatus`, latest `risk`, `alerts`, `watch`, `demo` |
| `POST /watch` | `POST /v1/watch` | `{wallet, mint}` | `201 Watch` new, `200 Watch` existing |
| `DELETE /watch/{watchId}` | `DELETE /v1/watch/{watchId}` | `?wallet=` **required** | `204` / `404` if not owned by that wallet |
| `GET /wallet/{pubkey}/watches` | `GET /v1/wallet/{pubkey}/watches` | – | `{items: Watch[]}` |
| `POST /sell/quote` | `POST /v1/sell/quote` | `{wallet?, inputMint, amount, outputMint?, slippageBps?}` | `SellQuote` with `quoteId`, `expiresAt`, and (M4) `quotedAt`, `contextSlot`, `routes[]`, `assessment`, `disclaimer`. See [execution.md](execution.md). |
| — | `POST /v1/sell/transaction` | `{wallet?, quoteId, acknowledgeWarnings?}` | `UnsignedSellTransaction` `{transactionBase64, lastValidBlockHeight}`; 409 if acknowledgement is required |
| `POST /sell/submit` | `POST /v1/sell/submit` | `{wallet, quoteId, signedTransactionBase64}` | `202 Sell` (`status: "submitted"`) |
| `GET /sell/{signature}` | `GET /v1/sell/{signature}` | – | `Sell` with refreshed `status`: `submitted` → `confirmed` → `finalized` / `failed` |
| `POST /demo/start` | `POST /v1/demo/start` | `{wallet}` | `202 {mint, watch, pushMode, steps}` |

### Extra route

| Route | Why |
|---|---|
| `GET /v1/wallet/{pubkey}/alerts?limit=1..200` | Alert feed for the Monitor screen (newest first). |

### Deprecated Phase 1 aliases (kept for one milestone, then removed)

| Old | Now |
|---|---|
| `POST /v1/devices` | `POST /v1/device` |
| `GET/POST /v1/wallets/{pubkey}/watchlist`, `DELETE …/watchlist/{mint}` | `/v1/wallet/{pubkey}/watches`, `POST /v1/watch`, `DELETE /v1/watch/{id}` |
| `GET /v1/wallets/{pubkey}/alerts` | `GET /v1/wallet/{pubkey}/alerts` |
| `POST /v1/exit/quote`, `POST /v1/exit/transaction` | `POST /v1/sell/quote`, `POST /v1/sell/transaction` |

## Token detail and liquidity intelligence (M3)

`GET /v1/token/{mint}` returns the latest stored intelligence for the token. If it is missing or older than 2 × `EXIT_POLL_INTERVAL`, the token is refreshed **on demand** (bounded at 8 s). If that fails, the last known result is returned with its `freshness`, or `intelligence: null` with `marketStatus: "unavailable"` if there has never been data. Formulas: [intelligence.md](intelligence.md).

| Need | Field |
|---|---|
| Current liquidity | `intelligence.liquidity.usd`, `.tokenSideUsd`, `.poolCount`, `.priceUsd` |
| Liquidity trend | `intelligence.trend[]`: per window `withdrawalPct` (price-adjusted), `nominalChangePct`, `priceChangePct`, `coverage` |
| Risk classification | `intelligence.classification.status` (`normal`, `elevated`, `significant`, `critical`, `insufficient_data`, and `stale_data` from M4), `.level`, `.signals[]` |
| Explanation | `intelligence.classification.explanation[]` |
| Ice thickness | `intelligence.iceThickness` (0–100), `.iceLabel`, `.stabilityScore` |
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
2. **Extra `POST /v1/sell/transaction` step** between quote and submit. Building the transaction only after the user reviews the quote keeps the blockhash fresh. It also lets the app verify the unsigned transaction **before** anything reaches the wallet.
3. **`/sell/submit` takes the wallet-signed transaction**, not a request to sign. The backend has no keys; submit only *relays*.
4. **`DELETE /v1/watch/{id}` requires `?wallet=`**, which must own the watch. This is not authentication (see limitations).
5. **`GET /v1/wallet/{pubkey}/alerts`** was added for the alert feed.

## Sell flow and signing guarantees

1. `POST /v1/sell/quote`: the backend fetches a Jupiter quote, keeps the raw route server-side for `EXIT_QUOTE_TTL` (default 30s), and returns a summary plus an opaque `quoteId` bound to the wallet.
2. The app shows the summary. **The user taps "Approve in wallet".** Nothing happens before this tap.
3. `POST /v1/sell/transaction`: single-use, and only for the wallet that requested the quote. The backend asks Jupiter for an **unsigned** transaction with the user as fee payer, and stores those exact bytes for 2 minutes.
4. On-device, `verifyUnsignedExitTransaction` checks the following and fails closed:
   - The transaction is valid legacy/v0 with no trailing bytes.
   - The user's wallet is the fee payer and the **only** signer.
   - No signatures are present.
   - It does not use a durable nonce.
   - It has not expired: the current block height comes from the app's own RPC (`EXPO_PUBLIC_SOLANA_RPC_URL`), not from the backend.
5. The wallet (Seeker Connect or Mobile Wallet Adapter) shows its **own** approval UI and signs on-device.
6. `POST /v1/sell/submit`: the backend accepts the transaction only if its message bytes are **identical** to what it built and the ed25519 signature verifies for the wallet. Then it broadcasts via RPC and records the sell.
7. `GET /v1/sell/{signature}` polls confirmation.

## Push payload contract

The FCM HTTP v1 message carries a `notification` (title/body) plus `data`:

```json
{ "type": "risk_alert", "mint": "<base58>", "alertId": "42", "level": "critical" }
```

It is sent on the Android channel `exit-risk-alerts`. The app validates the payload (`notification-routing.ts`) and opens `/token/[mint]?alertId=…`.

## Known gaps

- Rate limiting covers the auth endpoints only (per IP, in-memory, per instance).
- Holdings are not paginated; a busy wallet returned 3,152 token accounts in testing.
- Market data: verified live against CoinGecko's free GeckoTerminal API (same JSON as the Pro on-chain API). The Pro endpoint itself is unverified because there's no key yet.

# EXIT backend API (v1)

Base URL: `EXPO_PUBLIC_EXIT_API_URL` (dev: `http://10.0.2.2:8080` from the Android emulator).

Source of truth: `backend/internal/domain` + `backend/internal/httpapi`.
Mobile mirror: `mobile/src/lib/api/types.ts`. Change both together.

## Conventions

- JSON in and out. Unknown request fields are rejected (`400 invalid_request`).
- Token amounts are **base-unit integers as strings** (u64-safe), e.g. `"1000000"`.
- Addresses are base58 Solana public keys and are validated server-side.
- Every response carries an `X-Request-ID` header.
- Every error has the same shape:

```json
{ "error": { "code": "invalid_request", "message": "wallet: invalid Solana address" } }
```

| code | HTTP | meaning |
|---|---|---|
| `invalid_request` | 400 | validation failed |
| `not_found` | 404 | unknown route or resource |
| `quote_expired` | 410 | quote unknown, expired, already used, or owned by another wallet |
| `upstream_failure` | 502 | Jupiter / CoinGecko / RPC failed |
| `not_configured` | 503 | a required integration key is missing |
| `internal_error` | 500 | unexpected; details are logged server-side only |

## Endpoints

| Method | Path | Body | Response |
|---|---|---|---|
| GET | `/healthz` | – | `HealthResponse` (503 + `status: "degraded"` if DB is down) |
| POST | `/v1/devices` | `{wallet, pushToken, platform}` | `Device` (upsert by pushToken) |
| GET | `/v1/wallets/{wallet}/watchlist` | – | `{items: WatchedToken[]}` |
| POST | `/v1/wallets/{wallet}/watchlist` | `{mint}` | `201 WatchedToken` (idempotent) |
| DELETE | `/v1/wallets/{wallet}/watchlist/{mint}` | – | `204` / `404` |
| GET | `/v1/wallets/{wallet}/alerts?limit=1..200` | – | `{items: Alert[]}` newest first |
| POST | `/v1/exit/quote` | `{wallet, inputMint, amount, outputMint?, slippageBps?}` | `ExitQuote` with `quoteId`, `expiresAt` |
| POST | `/v1/exit/transaction` | `{wallet, quoteId}` | `UnsignedExitTransaction` |

## Exit flow and signing guarantees

1. App requests `/v1/exit/quote`. The backend fetches a Jupiter quote, keeps the
   raw route server-side for `EXIT_QUOTE_TTL` (default 30s) and returns a summary
   plus an opaque `quoteId`.
2. App shows the summary (amount in, minimum out, price impact, route) and the
   user confirms.
3. App requests `/v1/exit/transaction`. The quote is single-use and bound to the
   wallet that requested it. The backend asks Jupiter for an **unsigned**
   transaction with the user as fee payer and returns it base64-encoded.
4. App runs `verifyUnsignedExitTransaction` (fee payer == user, user is the only
   signer, no signatures present), then the user's wallet signs **on-device**
   via Seeker Connect or Mobile Wallet Adapter.

The backend holds no keys and has no code path that signs.

## Known gaps (next milestones)

- Wallet ownership is not yet authenticated: any client can read a wallet's
  watchlist/alerts or register a device for it. Plan: Sign-In With Solana
  (SIWS) session token, verified server-side.
- No rate limiting yet.

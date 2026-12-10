# EXIT

Non-custodial exit assistant for long-tail Solana tokens, built for Solana Mobile (Seeker).

EXIT watches liquidity, holders and trade flow for the tokens you hold, pushes an
alert when it sees signs of a liquidity pull, and lets you sell through Jupiter
from your own wallet. **Private keys never leave your device**: the backend only
builds unsigned transactions; your wallet signs them.

> Alerts are heuristics from on-chain data, not predictions or financial advice.

## Repository layout

```
mobile/    Expo + React Native app (from the official solana-foundation/templates
           mobile/expo-kit-wallet template)
backend/   Go 1.23+ API: net/http, SQLite (modernc.org/sqlite), Jupiter, CoinGecko
docs/      API contract and architecture notes
```

### Mobile (`mobile/`)

| Path | Responsibility |
|---|---|
| `src/app/` | Expo Router routes only (thin). Tabs: Monitor, Wallet, Tools, Settings |
| `src/lib/config/env.ts` | Public build-time config (`EXPO_PUBLIC_*`, no secrets) |
| `src/lib/api/` | Typed backend contract (`types.ts`), fetch wrapper with one `ApiError` shape, endpoint functions |
| `src/features/exit/data-access/` | React Query hooks: health, holdings, watches, alerts, token detail, demo |
| `src/features/exit-wallet/` | `useExitWallet()`: Seeker Connect first, MWA fallback behind one `WalletProviderPort`; normalized `WalletError`; pre-sign `verifyUnsignedExitTransaction` ([docs/wallet.md](docs/wallet.md)) |
| `src/features/sell/` | Sell state machine (quote → review → **user approves** → verify → wallet signs → submit → status) |
| `src/features/notifications/` | Channel, permission, native FCM token, re-registration on token refresh, tap / cold-start routing to `/token/[mint]` |
| `src/features/monitor/`, `src/features/token/` | Monitor screen (wallet, alerts, holdings, watches, demo) and token detail screen |
| `src/features/{wallet,tools,cluster,settings,shell}/` | Template features (unchanged) |

### Backend (`backend/`)

| Path | Responsibility |
|---|---|
| `cmd/exitd` | Entry point, graceful shutdown |
| `internal/config` | Env config, `.env` loader, log-safe `Summary()` (secrets shown only as set/unset) |
| `internal/domain` | Wire types and validation (base58 addresses, u64 amounts) |
| `internal/store` | SQLite with embedded, versioned migrations |
| `internal/httpapi` | Routes, uniform error envelope, request-ID/recover/log middleware, quote cache |
| `internal/jupiter` | Quote + **unsigned** swap transaction builder |
| `internal/coingecko` | On-chain pool API client: Pro (key) or free GeckoTerminal; shared rate limiter, retries with backoff |
| `internal/market` | Token-side resolution, liquidity invariant, contradiction checks, cache + request coalescing |
| `internal/intel` | **Liquidity intelligence** (pure): aggregation, price-adjusted withdrawals, exit cost, safe exit size, stability, ice thickness, classification ([docs/intelligence.md](docs/intelligence.md)) |
| `internal/monitor` | Background polling of watched tokens → snapshots → intelligence → alerts; restart-safe |
| `internal/solana` | RPC (holdings, broadcast, status), base58, signed-vs-built transaction check |
| `internal/push` | `Notifier`: FCM HTTP v1, or a **simulated** logger when Firebase is not configured |
| `internal/alerting` | Alert engine (crossings, cooldowns, repeated deterioration, sustained drain) + store/push alerts |
| `internal/auth` | Sign-In With Solana: nonces, signature verification, hashed sessions ([docs/security.md](docs/security.md)) |
| `internal/execution` | Jupiter quote assessment, warnings and acknowledgement, EXIT-model comparison harness ([docs/execution.md](docs/execution.md)) |

API reference: [docs/api.md](docs/api.md). Security: [docs/security.md](docs/security.md). Notifications: [docs/notifications.md](docs/notifications.md).

## Prerequisites

- Node.js (tested with 26.7) and npm
- Go 1.23+ (tested with 1.27.5)
- Android SDK with platform **37**, build-tools **37.0.0**, NDK **27.1.12297006** (Gradle downloads them), JDK 17, and **≥ 12 GB free disk** for the first native build. See [docs/android.md](docs/android.md).
- An Android device or emulator with a Mobile Wallet Adapter wallet installed (Seeker, or e.g. Phantom/Solflare). Expo Go will **not** work; use a dev build.

## Run the backend

```bash
cd backend
cp .env.example .env    # fill in keys locally; .env is gitignored
go test ./...
go run ./cmd/exitd
curl -s localhost:8080/healthz
```

## Run the app

```bash
cd mobile
cp .env.example .env
npm install
npm run typecheck && npm run lint:check && npm test
cd android && ./gradlew assembleDebug -PreactNativeArchitectures=arm64-v8a   # after `npx expo prebuild -p android`
```

Install, `adb reverse`, release signing and FCM setup: [docs/android.md](docs/android.md).

Demo: with the backend running (`EXIT_DEMO_ENABLED=true`, the default in development), connect a wallet and tap **Start demo**. A synthetic DEMO token gets three labelled `[Demo]` alerts over about 20 seconds.

For push notifications, add your Firebase `google-services.json` to `mobile/` (gitignored); `app.config.js` picks it up
automatically. Backend setup: [docs/notifications.md](docs/notifications.md).

## Configuration essentials (M4)

| Variable | Default | Notes |
|---|---|---|
| `EXIT_AUTH_REQUIRED` | `true` | Must be true in production |
| `EXIT_AUTH_DOMAIN` / `EXIT_AUTH_URI` | `example.com` / `https://example.com` | Must equal the app's `EXPO_PUBLIC_AUTH_DOMAIN` / `EXPO_PUBLIC_AUTH_URI`; production refuses the placeholder |
| `EXIT_SESSION_TTL` / `EXIT_NONCE_TTL` | `12h` / `5m` | |
| `EXIT_QUOTE_IMPACT_WARN_PCT` / `_ACK_PCT` / `EXIT_QUOTE_COST_ACK_PCT` | 5 / 15 / 15 | Quote warnings; acknowledgement thresholds |
| `FCM_CREDENTIALS_FILE` | unset = simulated push | Firebase **service-account** JSON (backend only) |

Full lists: `backend/.env.example`, `mobile/.env.example`.

## Known limitations

- **No APK has been built yet.** The native Gradle build downloaded all toolchains, then failed with `No space left on device`. Wallet connect/sign has **not** been exercised on a device.
- **Push is simulated** until Firebase files exist. The backend `/healthz` reports `push: "simulated"`, and the app's local test notification is labelled as simulated.
- Wallet authentication (SIWS) and per-IP auth rate limiting are implemented but **not yet tested with a real wallet on a device**.
- Real FCM delivery is untested (no Firebase credentials); simulated mode is clearly labelled.
- EXIT's exit-cost model can be off in **both** directions versus Jupiter (see docs/execution.md). The Jupiter quote is authoritative.
- Market data runs live on CoinGecko's free GeckoTerminal API (development; ≈10 tokens at a 60s interval). Production needs `COINGECKO_API_KEY`. Exit-cost math assumes constant-product pools; concentrated-liquidity pools are approximated (see docs/intelligence.md).
- Holdings are not paginated.

## Security rules

- CoinGecko, Jupiter and RPC keys live only in `backend/.env`. Nothing secret goes in `EXPO_PUBLIC_*`.
- The backend never signs. The app verifies every backend-built transaction (fee payer and sole signer = user) before asking the wallet to sign.
- `.env`, `google-services.json`, service-account JSON, keystores and `*.db` are gitignored.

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
| `src/features/exit/data-access/` | React Query hooks for health, watchlist, alerts |
| `src/features/exit-wallet/` | Wallet abstraction: Seeker Connect first, Mobile Wallet Adapter fallback; on-device signing; pre-sign transaction verification |
| `src/features/notifications/` | Expo Notifications: channel, permission, native FCM token, backend registration |
| `src/features/monitor/` | Monitor screen and its UI components |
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
| `internal/coingecko` | On-chain pool data (Analyst API, server-side key) |

API reference: [docs/api.md](docs/api.md).

## Prerequisites

- Node.js (tested with 26.7) and npm
- Go 1.23+ (tested with 1.27.5)
- Android SDK with platform **37** and build-tools **37.0.0** (React Native 0.88), JDK 17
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
npm run typecheck && npm run lint:check
npm run android         # expo run:android — builds and installs the dev client
```

For push notifications, add your Firebase `google-services.json` (gitignored) and set
`android.googleServicesFile` in `app.json`.

## Security rules

- CoinGecko, Jupiter and RPC keys live only in `backend/.env`. Nothing secret goes in `EXPO_PUBLIC_*`.
- The backend never signs. The app verifies every backend-built transaction (fee payer and sole signer = user) before asking the wallet to sign.
- `.env`, `google-services.json`, service-account JSON, keystores and `*.db` are gitignored.

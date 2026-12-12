# EXIT

Jupiter can watch your price, and it takes custody of your tokens to do it. EXIT watches the liquidity, the holders and the trade flow, the things that move before the price does, and your tokens never leave your wallet. When liquidity starts leaving the pools behind a token you hold, EXIT pushes an alert to your phone. You tap it, the sell sheet opens with a live route, you sign in your own wallet, and you are out.

**Who it is for:** people holding long-tail Solana tokens on a Seeker or any Android phone, who cannot watch the pools all day.

**Demo video:** _link to be added_ · **APK:** _GitHub release to be added_

> Alerts are heuristics from on-chain pool data, not predictions or financial advice.

## Screenshots

_To be added: Home (ice sheets), token verdict, sell sheet, alert on a locked screen._

## How CoinGecko API is used

The CoinGecko key lives only in the Go backend's `.env`. The app never calls CoinGecko and never ships a key. Every screen that shows CoinGecko data carries a "Data by CoinGecko" link.

| Endpoint (on-chain API, `/onchain` on Pro) | Used for | Cadence |
|---|---|---|
| `GET /networks/solana/tokens/{address}/pools` | Reserve, price, quote price, fee tier, txns and pool age for the token's pools. Feeds the liquidity index, exit cost, safe size, and the verdict rows "oldest pool", "24h buys/sells" and "pools" | Every 20s for thin watched tokens, about once a minute for the rest; on demand for holdings and token detail |
| `GET /networks/solana/tokens/{address}` | `fdv_usd`, `total_reserve_in_usd` (the "liquidity against FDV" row), symbol and name | Token detail, cached 5 minutes |
| `GET /networks/solana/tokens/{address}/info` | `mint_authority`, `freeze_authority`, `holders.distribution_percentage.top_10` | Token detail, cached 5 minutes |

Without `COINGECKO_API_KEY` the backend uses CoinGecko's free GeckoTerminal API (same JSON) with a client-side rate limit. That is fine for development and the demo, not for production.

### The liquidity index, and why `reserve_in_usd` alone is wrong

The obvious trigger is "reserve fell 30%, alert". It fires on every ordinary price drop.

Take a constant-product pool with token reserve `x`, quote reserve `y` and `k = x·y`, fixed while nobody adds or removes liquidity. The pool price is `p = y/x`, so `y = √(k·p)`. Both sides hold equal value, so with the quote asset's USD price `q`:

```
reserve_in_usd = 2·y·q = 2·√(k·p)·q
```

The token's USD price is `P = p·q`, so:

```
reserve_in_usd = 2·√(k·P·q)
```

The reserve scales with `√P`. If the price halves with no liquidity removed, the reserve still falls by a factor of √2, about 29%, and a naive 30% threshold almost fires on a routine dump. EXIT divides the price out:

```
liquidity_index = reserve_in_usd / √price_usd   (∝ √k)
```

It stays put when the price moves and moves only when liquidity is added or removed. Check: the price halves, the reserve falls to 0.707 of its value, `√price` falls to 0.707, and the index is unchanged. This is tested in `backend/internal/alerting/watchrule_test.go` (`TestIndexIgnoresPriceMoves`).

The index is computed per pool and summed across the token's pools, because long-tail liquidity is split across venues, and liquidity moving from one pool to another is not a rug. A pool missing from one poll carries its last value forward, so a data gap never reads as a withdrawal.

**The trigger that ships (one type):** fire when the index falls below `trailing_max(60 min) × (1 - 25%)`. Suppression: two consecutive polls below (debounce); at most one alert per watch per 15 minutes; no alert in a watch's first 5 minutes; tokens under $1,000 of reserve never fire; recovery resets the trailing max.

**What the user sees** is never the raw index. Thickness is `min(100, 100 × safeSizeUsd / positionValueUsd)`, where the safe size is the largest sell costing under 2% (price impact plus fee) against the pools. It is drawn as a sheet of ice: Solid 70-100, Hairline 40-70, Cracking 15-40, Breaking 0-15.

**Limits of the model.** Concentrated-liquidity pools on Orca and Raydium do not follow a constant-product curve, so the index is an approximation there. Two things keep it usable: it is only ever used as a relative change over a short window, where the approximation error largely cancels; and the sum is dominated by the deepest pool.

**Scaling.** Polling is deduplicated by mint, never per user. Thin watched tokens are polled every 20 seconds and everything else about once a minute. With the Analyst plan's rate limit that covers on the order of a hundred thin tokens per backend; beyond that, the next step is sharding mints across instances, not a job queue.

## How Solana Mobile is used

- **Seeker Connect first, Mobile Wallet Adapter as fallback**, behind one `useExitWallet()` port (`mobile/src/features/exit-wallet`). See [docs/wallet.md](docs/wallet.md).
- **Signing:** when the sell sheet opens, the Go backend fetches a Jupiter route and builds the **unsigned** swap transaction (token to USDC) in the same call. Before anything reaches the wallet, the app checks on-device that the user is the fee payer and the only signer, that there are no signatures and no durable nonce, and that the blockhash is current. The wallet shows its own approval UI, signs and sends (`signAndSendTransactions`). The backend records the signature, confirms it with `getTransaction`, takes the USDC received from the wallet's real balance change, and one hour later works out what holding on would have been worth.
- **Sign-In With Solana** proves wallet ownership to the backend. Sessions are hashed server-side.
- Built from the official `solana-foundation/templates` `mobile/expo-kit-wallet` template. Native app, no web view.

## Architecture

```
Seeker / Android app ──REST──▶ Go service ──keyed calls──▶ CoinGecko API
   (Expo, template)            (poller, trigger,           (pools, tokens, info)
        │      ▲                quotes, SQLite)
  sign  │      │ FCM push            │ unsigned tx
        ▼      │                     ▼
Seeker Connect / MWA ──signed tx──▶ Jupiter + Solana RPC
```

The key stays on the server, because shipping it in the APK would expose it to anyone who unzips the app. The tokens stay in the wallet, because the server only builds transactions and never signs them. The server is also why push works at all: a phone cannot poll pools while it is asleep.

| Path | Responsibility |
|---|---|
| `backend/internal/alerting/watchrule.go` | Liquidity index, the `liquidity_drop` rule and its suppression, alert copy, thickness |
| `backend/internal/monitor` | Poller: dedupe by mint, two cadence tiers, snapshots, per-watch evaluation |
| `backend/internal/intel` | Exit cost and safe size (constant-product, fee-aware), plus the M3 risk read-out |
| `backend/internal/httpapi` | REST API, holdings analytics, verdict rows, demo replay ([docs/api.md](docs/api.md)) |
| `backend/internal/push` | FCM HTTP v1, Android high priority; simulated logger without Firebase |
| `backend/internal/solana`, `backend/internal/jupiter` | Hand-rolled Solana JSON-RPC (balances, block height, signature status, `getTransaction`) and Jupiter swap API clients |
| `backend/cmd/pushlatency`, `backend/deploy` | Push latency probe; Caddy + systemd deployment ([backend/deploy/DEPLOY.md](backend/deploy/DEPLOY.md)) |
| `mobile/src/features/ice` | The ice sheet: SVG, cracks that spread with Reanimated when thickness drops |
| `mobile/src/features/monitor`, `token`, `sell`, `settings` | Home, verdict, sell sheet, settings |
| `mobile/src/features/notifications` | FCM token, re-registration, tap routing in foreground, background and cold start |

## Setup

Backend (Go 1.23+; tested with 1.27):

```bash
cd backend
cp .env.example .env    # fill in keys locally; .env is gitignored
go test ./...
go run ./cmd/exitd
curl -s localhost:8080/healthz
```

App (Node 22+, Android SDK, JDK 17+; Expo Go will not work, use a dev build):

```bash
cd mobile
cp .env.example .env    # EXPO_PUBLIC_EXIT_API_URL = http://localhost:8080 with `adb reverse tcp:8080 tcp:8080`
npm install
npm run typecheck && npm run lint:check && npm test
npx expo prebuild -p android
cd android && ./gradlew assembleRelease -PreactNativeArchitectures=arm64-v8a --no-parallel --max-workers=4
```

The release APK allows plain HTTP only to `localhost`, `127.0.0.1` and `10.0.2.2` (`mobile/plugins/with-local-cleartext.js`), so it can reach a local backend through `adb reverse`. Any other backend must be served over HTTPS. On an 8 GB machine, `--no-parallel` avoids a Gradle worker deadlock seen during native builds.

Signing, `adb reverse`, Firebase and release details: [docs/android.md](docs/android.md), [docs/notifications.md](docs/notifications.md). Push stays simulated (logged by the backend, labelled in the app) until `FCM_CREDENTIALS_FILE` and `mobile/google-services.json` exist.

## Known limitations

- **Not yet verified on a device.** The release APK builds (arm64-v8a, about 49 MB), but wallet connect, signing and push delivery have not been exercised on hardware. Push latency (alert decided to notification on a locked screen) is **not yet measured**; it will be stated here as a median and worst case once it is.
- Wallet-signature auth (SIWS) is implemented but has not yet been tested with a real wallet. With `EXIT_AUTH_REQUIRED=false` (development only), the public key is the identity and anyone who knows it can read its holdings.
- The index is an approximation on concentrated-liquidity pools (see above).
- Xiaomi, Oppo and Vivo battery managers kill background apps aggressively and can delay or drop notifications. Test on a second manufacturer before judging latency.
- The wallet sends the transaction itself, so the backend learns about a sell only from `/sell/submit`. If that call fails after the wallet sent, the swap still happened but EXIT has no record of it; the app shows the signature and an explorer link.
- The warning acknowledgement for extreme-impact quotes is enforced in the app, because the unsigned transaction is part of the quote response.
- The backend talks to Solana and Firebase over plain HTTP (JSON-RPC and FCM HTTP v1) with small hand-written clients rather than solana-go or the Firebase Admin SDK, to keep the binary and its dependency list small.
- Holdings are not paginated, and first-look market data for many tokens fills in over a few refreshes because of rate limits.

## Demo data disclosure

Demo mode (Settings, or Home > Start demo) replays a **real** liquidity removal against a synthetic position. While it is on, every screen shows:

> Demo - replaying a real liquidity removal on Patchup, 2026-12-10. No real transaction will be signed.

The event: on 2026-12-10 at 00:37:28 UTC, the creator of the PumpSwap Patchup/SOL pool `7E8DcFd8CM5k6ranKahaGg7jiGVTDBMxiCWeK4Z46hBN` withdrew all liquidity (about 1,224 SOL plus 774.6M Patchup, roughly $152k) in transaction `u5ED7rzc4wgRGhfFt41z8qRxSEFWuK1JRYBszTknqC21geah8ZeWaN5r1pGD8Ai5cBwZA8ajFnyuaRE6G8iFUHx`. Vault balances come from that and earlier on-chain transactions; prices come from GeckoTerminal 1-minute candles. Which values are derived, and how, is recorded per point in `backend/internal/httpapi/testdata/demo_rug.json`. The engine, poller rule, trigger and notification path are the real ones; only the pool data is injected, on a compressed clock (the ice breaks at about t+20s and the alert fires at about t+35s). The sell sheet shows a simulated quote and nothing can be signed.

## Attribution

Data by [CoinGecko](https://www.coingecko.com/en/api).

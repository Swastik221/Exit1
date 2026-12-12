# EXIT security model (M4)

EXIT is **non-custodial**. The backend holds no private keys and no signing secrets, and it never signs a transaction. Users sign everything on their own device in their own wallet (Seeker Connect or Mobile Wallet Adapter).

## Wallet authentication: Sign-In With Solana (SIWS)

```
app                                   backend                                  wallet
 │ POST /v1/auth/challenge {wallet} ─▶ nonce = 128 random bits (crypto/rand)
 │                                     message = SIWS text (below), stored with nonce
 │ ◀── {nonce, message, expiresAt}
 │ validateSignInMessage(): domain, URI, wallet, version, nonce,
 │   not expired, lifetime ≤ 15 min, not future-dated   ── refuses anything else
 │ ───────────────────────────────────────────────────────────── signMessage(bytes) ─▶ user approves
 │ ◀──────────────────────────────────────────────────────────── 64-byte ed25519 signature
 │ POST /v1/auth/verify {wallet, nonce, signature(base58)} ─▶
 │                                     verify signature over the STORED message (client cannot supply it)
 │                                     consume nonce: single conditional UPDATE (used_at IS NULL AND unexpired AND same wallet)
 │                                     token = "exs_" + 256 random bits; store SHA-256(token) only
 │ ◀── {token, wallet, expiresAt}
 │ Authorization: Bearer exs_...  on wallet-scoped routes
```

The signed message binds the domain, wallet address, statement, audience URI, version, chain, nonce, issue time and expiry:

```
example.com wants you to sign in with your Solana account:
9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM

Sign in to EXIT. This request does not trigger a blockchain transaction or cost any fees.

URI: https://example.com
Version: 1
Chain ID: mainnet
Nonce: b46d0c889ed1e9c8429030a033bda8ad
Issued At: 2026-12-10T02:46:46Z
Expiration Time: 2026-12-10T02:51:46Z
```

| Property | How it is enforced |
|---|---|
| Nonce unpredictable | 16 bytes from `crypto/rand` |
| Single use | Conditional `UPDATE ... WHERE used_at IS NULL`; tested with 20 concurrent verifies (exactly 1 succeeds) |
| Expiry | `EXIT_NONCE_TTL`, default 5 m; checked in the same conditional `UPDATE` |
| Bound to the wallet | The nonce row stores the wallet; another wallet presenting it is rejected |
| The message can't be altered | The server verifies against the message it stored. The request rejects unknown fields, so a client can't submit its own `message`. |
| Failed attempts don't lock out the owner | An invalid signature does not consume the nonce |
| Nonce flooding | At most 5 outstanding nonces per wallet; expired rows are pruned |
| Brute force and abuse | Per-IP token bucket on `/v1/auth/*`: `EXIT_AUTH_RATE_PER_MIN` (20), burst 10. `X-Forwarded-For` is only trusted with `EXIT_TRUST_PROXY_HEADERS=true` |
| Session theft from the database | Only `SHA-256(token)` is stored |
| Session lifetime | `EXIT_SESSION_TTL`, default 12 h; `POST /v1/auth/logout` revokes. Sessions survive server restarts. |
| Phishing through a compromised backend | The app signs only after checking domain, URI, wallet and lifetime against its own configuration (`EXPO_PUBLIC_AUTH_DOMAIN`, `EXPO_PUBLIC_AUTH_URI`) |
| Token storage on the device | `expo-secure-store` (Android Keystore), mirrored in memory; never logged. A 401 response clears it. |

## Authorization: wallet ownership

With authentication on (the default, and **mandatory in production**), the wallet comes **only from the session**. Any wallet the client supplies (path, query or body) is optional, but it must match the session, or the request gets **403**. Requests with no or invalid token get **401**.

| Route | Rule |
|---|---|
| `POST/DELETE /v1/device` | The token is bound to the session wallet; you can only unregister your own tokens |
| `GET /v1/wallet/{pubkey}/holdings`, `/watches`, `/alerts` | `{pubkey}` must equal the session wallet |
| `POST /v1/watch`, `DELETE /v1/watch/{id}` | A watch is created for, and deleted only by, its owner (another wallet's ID gets 404) |
| `POST /v1/sell/quote`, `/transaction`, `/submit` | Quote, built transaction and submit are all bound to the session wallet |
| `GET /v1/sell/{signature}` | Owner only (other wallets get 404 so the sell's existence isn't revealed) |
| `POST /v1/demo/start` | Signed-in wallets only; authentication is checked before any configuration error |
| `GET /v1/token/{mint}` | Public market data; `watch` status appears only for the signed-in wallet, and `?wallet=` is ignored when auth is on |
| `GET /healthz`, `/v1/auth/challenge`, `/v1/auth/verify` | Public (auth endpoints are rate-limited) |
| Deprecated Phase 1 aliases | Same rules as the routes they alias |

**Development mode:** `EXIT_AUTH_REQUIRED=false` restores M1-M3 behaviour, trusting client-supplied wallets. The server logs a warning, and **refuses to start** this way when `EXIT_ENV=production`. Production also refuses the placeholder `EXIT_AUTH_DOMAIN=example.com` and a non-https `EXIT_AUTH_URI`.

## Transactions

Unchanged from M2, and not weakened:
- The backend builds **unsigned** transactions only (Jupiter `/swap`).
- The app runs `verifyUnsignedExitTransaction` (fee payer and sole signer, no signatures, no durable nonce, not expired, no trailing bytes) before the wallet is asked to sign.
- `/sell/submit` relays only a transaction whose message is byte-identical to what EXIT built, with a valid signature from the session wallet.
- **New in M4:** quotes with extreme price impact or cost need an explicit user acknowledgement (`acknowledgeWarnings`) before a transaction is built. See [execution.md](execution.md).

## Secrets

| Secret | Where it lives | Never in |
|---|---|---|
| CoinGecko Pro key | backend env `COINGECKO_API_KEY` | the app, logs (reported as set/unset) |
| Jupiter key (optional) | backend env | the app, logs |
| RPC URL with provider key | backend env | logs, error messages (RPC errors omit the URL; tested) |
| Firebase service account | file named by `FCM_CREDENTIALS_FILE` (backend) | the app; `app.config.js` refuses a service-account file |
| `google-services.json` | `mobile/` (gitignored); it's public client config shipped in the APK by design | git |
| Session tokens | device keystore; backend stores only their hash | logs |

Verification in M4: the repo and the shipped Android bundle contain no key names or private-key material; the server log of an auth-enabled run contains no `exs_`, `Bearer `, private-key or API-key strings.

## Outstanding concerns
- **No device test yet.** SIWS signing with Seeker Connect and MWA is type-checked and unit-tested, but not exercised on a phone, and wallets differ in message-signing return formats (handled: 64-byte signature, or message + signature).
- **Holdings are public on-chain data** but now require a session, which is stricter than necessary and intentional.
- **No account-level rate limits** beyond authentication; wallet-scoped endpoints rely on the session.
- **Single-instance limiter.** The rate limiter is in-memory per process; multiple backend replicas each enforce their own limit.
- **Session tokens can't be bound to a device.** A stolen token works until it expires or is revoked.
- **No CSRF concern** today, because only the native app uses bearer tokens. Revisit this if a web client with cookies is added.

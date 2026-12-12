# Push notifications (FCM), M4

## Delivery status

| Mode | When | What happens |
|---|---|---|
| **Real FCM** | `FCM_CREDENTIALS_FILE` points at a Firebase **service-account** JSON | FCM HTTP v1 send with OAuth2 |
| **Simulated** | No credentials | The backend logs "push SIMULATED" with the token suffix only. **Nothing reaches a device.** `/healthz` reports `push: "simulated"`, ledger rows are `simulated`, and these are never counted as delivered. |

**M4 verification status: real delivery has NOT been tested.** No Firebase project or credentials were available. The FCM client is tested against a local HTTP server that speaks FCM's error format, and the app's routing logic is unit-tested.

## Backend behaviour
- **Registration:** `POST /v1/device {pubkey, fcmToken, platform}` (204) binds the token to the **session wallet** (an upsert by token, so a token moving to another wallet is reassigned). `DELETE /v1/device {pushToken}` unregisters (the app calls it on sign-out or disconnect). You can only remove your own tokens.
- **Token rotation:** the app listens for FCM token changes and re-registers the new token for the signed-in wallet.
- **Invalid tokens:** UNREGISTERED (404), an "invalid registration token" INVALID_ARGUMENT, and SENDER_ID_MISMATCH all cause the token to be **deleted** (ledger status `pruned`).
- **Retries:** network errors, 429, 5xx, UNAVAILABLE, INTERNAL and QUOTA_EXCEEDED are retried up to 3 attempts with 1s/2s backoff, honouring `Retry-After`. Other 4xx errors are permanent (`failed`, not retried).
- **No duplicates:** the `push_deliveries` ledger has one row per (alert, device) and is claimed **before** sending. A retried round, a crash-restart or a concurrent sender can't push the same alert to the same device twice. A `pending` claim older than 5 minutes, from a crashed send, can be reclaimed.
- **Cooldowns:** alert cooldowns and deduplication (M3 alert engine) decide *whether* an alert exists; the ledger decides *whether a device already got it*.
- **On the device:** `android.collapse_key` and `notification.tag` are set to the token mint, so a newer alert for the same token replaces the older one in the tray.
- **Logging:** delivery logs carry alert ID, device ID, status and error class. Never the device token (only a 6-character suffix in simulated mode), the title or body, or credentials. FCM error strings are built without the token or URL (tested).
- **Credential safety:** `NewFCMFromFile` refuses anything that isn't `"type": "service_account"`, including an accidentally supplied `google-services.json`. The mobile `app.config.js` refuses a service-account file passed as client config.

## Mobile behaviour (unchanged routing, now auth-aware)
- Permission, the Android channel `exit-risk-alerts`, and the native FCM token come from Expo Notifications.
- Registration happens only for the **signed-in** wallet.
- Permission is requested once when a wallet connects; the result shows on the Home wallet card.
- Foreground: a banner is shown and alert and token data are refreshed. Background taps and killed-app cold starts route to `/token/[mint]?alertId=...&from=<thicknessBefore>`, deduplicated per notification (unit-tested). The screen records the tap, shows the alert, lets the ice crack from its pre-alert thickness to now, and opens the sell sheet with a route for the whole position already being fetched.
- The "Send local test notification (simulated, not FCM)" button exercises display and routing without FCM.

## Steps to enable real delivery
1. Create a Firebase project, and add an Android app with package **`app.exit.mobile`**.
2. Download **`google-services.json`** and save it as `mobile/google-services.json` (gitignored), or set `GOOGLE_SERVICES_JSON=/path/to/file`. `app.config.js` picks it up automatically.
3. Rebuild the native app (`npx expo prebuild -p android`, then `./gradlew assembleDebug`). The app can now obtain FCM tokens.
4. In Firebase, go to Project settings → Service accounts → Generate new private key. Store it **outside the repo**, for example at `/etc/exit/fcm-service-account.json` with mode 0600.
5. Set `FCM_CREDENTIALS_FILE=/etc/exit/fcm-service-account.json` for the backend and restart. Check that `/healthz` shows `push: "fcm"`.
6. On a device: connect the wallet and allow notifications when asked, then tap **Start demo** (or `POST /v1/demo/start {pubkey}`). Expect one `[Demo]` push at about t+35s; tapping it opens the demo token, the ice cracks, and the sell sheet opens. Confirm `push_deliveries` rows show `delivered` and the alert row has `delivered_at` and `tapped_at`.
7. Latency: lock the phone, run `go run ./cmd/pushlatency -wallet <pubkey> -n 10` on the backend box, and note when each notification appears.

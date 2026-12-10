# Wallet integration

App code uses one hook, `useExitWallet()` (`mobile/src/features/exit-wallet`). It never talks to a wallet SDK directly.

```ts
interface ExitWallet {
  status: 'restoring' | 'disconnected' | 'connecting' | 'connected'
  address: string | null            // base58 public key
  source: 'seeker-connect' | 'mobile-wallet-adapter' | null
  seekerAvailability: 'certified' | 'other' | 'none' | 'unsupported' | 'checking'
  error: WalletError | null
  connect(): Promise<string>
  disconnect(): Promise<void>
  signTransaction(bytes: Uint8Array): Promise<Uint8Array>   // wallet shows its own approval UI
}
```

## Providers

Both providers implement `WalletProviderPort` (`wallet-ports.ts`): `restore`, `connect`, `disconnect` and `signTransaction`. Every method rejects with a normalized `WalletError`.

| | Seeker Connect (primary) | Mobile Wallet Adapter (fallback) |
|---|---|---|
| Package | `@solana-mobile/seeker-connect-react-native` 0.2.0 | `@wallet-ui/react-native-kit` (template) |
| Used when | Native module present **and** `walletAvailability()` is `certified` or `other` | Seeker Connect unsupported (iOS, missing module) or it reports no reachable wallet |
| Session persistence | Native cache; `SeekerConnect.restore()` | Auth token in AsyncStorage (`@wallet-ui`) |
| Restore on restart | Yes | Yes |
| Timeout | `associationTimeoutMs: 30s` plus an app-level 90s connect / 120s sign | App-level 90s connect / 120s sign |

The last-used provider is stored in MMKV (`exit-wallet` → `lastSource`) and is restored first.

**Fallback rule:** EXIT falls back from Seeker Connect to MWA **only** when Seeker Connect reports `unavailable`. If the user *rejects* a Seeker Connect prompt, EXIT does not open a second wallet prompt.

## Error codes (`WalletError.code`)

| code | Seeker Connect source | MWA source |
|---|---|---|
| `unavailable` | `no-wallet-found`, `not-configured`, `no-activity` | `ERROR_WALLET_NOT_FOUND` |
| `rejected` | `cancelled`, `authorization-declined`, `request-declined` | `ERROR_ASSOCIATION_CANCELLED`, protocol `-1`, `-3`, `CancellationException` |
| `timeout` | `association-failed`, app timeout | `ERROR_SESSION_TIMEOUT`, app timeout |
| `session_lost` | `session-closed` | `ERROR_SESSION_CLOSED` |
| `signing_failed` | `wallet-error` while signing | protocol `-2`, `-4`, or an unknown error while signing |
| `not_connected` | sign called without a session | same |

Mapping and timeout behaviour are unit-tested in `wallet-errors.test.ts`.

## Signing rules

- Private keys stay in the wallet. EXIT passes serialized bytes in and gets signed bytes back.
- Nothing is signed automatically. The only path to `signTransaction` is the sell flow's `approve()`, called from the user's **Approve in wallet** tap. The wallet then shows its own confirmation screen.
- Before signing, `verifyUnsignedExitTransaction` must pass (see `docs/api.md`). It has 17 unit tests covering valid, malicious and malformed transactions.
- The backend independently rejects any submitted transaction whose message differs from the one it built, or whose signature does not verify.

## Verification status

| Check | Status |
|---|---|
| Type-safe integration with both SDKs | ✅ `tsc` |
| Error mapping and timeouts | ✅ unit tests |
| Connect / restore / disconnect / sign on a real device | ❌ **not yet verified**: no APK could be built (disk full) and no device was attached |

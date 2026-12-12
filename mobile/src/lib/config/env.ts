// Public, build-time configuration. Only EXPO_PUBLIC_* variables are inlined
// into the bundle, and anything here ships inside the APK - never put secrets
// (CoinGecko/Jupiter keys, RPC keys) in these variables. Those live on the
// Go backend only.

function readUrl(name: string, value: string | undefined, fallback: string): string {
  const raw = (value ?? '').trim() || fallback
  try {
    const url = new URL(raw)
    return url.toString().replace(/\/$/, '')
  } catch {
    console.warn(`[env] ${name} is not a valid URL (${raw}); using ${fallback}`)
    return fallback
  }
}

export const env = {
  // Android emulator reaches the host machine at 10.0.2.2.
  exitApiUrl: readUrl('EXPO_PUBLIC_EXIT_API_URL', process.env.EXPO_PUBLIC_EXIT_API_URL, 'http://10.0.2.2:8080'),
  // Wallets require an absolute https identity URI; custom schemes can end Seeker wallet sessions.
  appIdentityUri: readUrl(
    'EXPO_PUBLIC_APP_IDENTITY_URI',
    process.env.EXPO_PUBLIC_APP_IDENTITY_URI,
    'https://example.com',
  ),
  // Public mainnet RPC used ON-DEVICE to check transaction expiry (block height)
  // independently of the EXIT backend. Use a keyless public endpoint here.
  solanaRpcUrl: readUrl(
    'EXPO_PUBLIC_SOLANA_RPC_URL',
    process.env.EXPO_PUBLIC_SOLANA_RPC_URL,
    'https://api.mainnet-beta.solana.com',
  ),
  appName: 'EXIT',
} as const

const identityHost = new URL(env.appIdentityUri).host

/**
 * Sign-In With Solana: the app refuses to sign a challenge for any other
 * domain/URI. Must match the backend's EXIT_AUTH_DOMAIN / EXIT_AUTH_URI.
 */
export const authEnv = {
  domain: (process.env.EXPO_PUBLIC_AUTH_DOMAIN ?? '').trim() || identityHost,
  uri: readUrl('EXPO_PUBLIC_AUTH_URI', process.env.EXPO_PUBLIC_AUTH_URI, env.appIdentityUri),
} as const

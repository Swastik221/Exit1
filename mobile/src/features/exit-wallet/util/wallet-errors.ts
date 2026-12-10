// Normalizes Seeker Connect and Mobile Wallet Adapter failures into one error
// type so UI code never has to know which provider was used.
// Pure module (no React Native imports) so it is unit-testable with node --test.

export type WalletErrorCode =
  | 'unavailable' // no compatible wallet app on this device
  | 'rejected' // user cancelled or declined in the wallet
  | 'timeout' // wallet did not respond in time
  | 'session_lost' // wallet session closed mid-request
  | 'signing_failed' // wallet failed to sign
  | 'not_connected' // operation needs a connected wallet
  | 'unknown'

export type WalletOperation = 'connect' | 'sign' | 'disconnect' | 'restore'

export class WalletError extends Error {
  readonly code: WalletErrorCode
  readonly operation: WalletOperation
  readonly cause: unknown

  constructor(code: WalletErrorCode, operation: WalletOperation, message: string, cause?: unknown) {
    super(message)
    this.name = 'WalletError'
    this.code = code
    this.operation = operation
    this.cause = cause
  }
}

const MESSAGES: Record<WalletErrorCode, Record<WalletOperation, string> | string> = {
  unavailable: 'No compatible wallet found. Install a Solana Mobile wallet (e.g. Seed Vault, Phantom, Solflare).',
  rejected: {
    connect: 'Wallet connection was cancelled.',
    sign: 'You declined the transaction in your wallet. Nothing was signed.',
    disconnect: 'Disconnect was cancelled.',
    restore: 'Wallet session could not be restored.',
  },
  timeout: 'The wallet did not respond in time. Open your wallet app and try again.',
  session_lost: 'The wallet session closed unexpectedly. Please try again.',
  signing_failed: 'Your wallet could not sign this transaction.',
  not_connected: 'Connect a wallet first.',
  unknown: 'Something went wrong with the wallet.',
}

export function walletErrorMessage(code: WalletErrorCode, operation: WalletOperation): string {
  const m = MESSAGES[code]
  return typeof m === 'string' ? m : m[operation]
}

function field(error: unknown, key: 'code' | 'message'): string {
  if (typeof error === 'object' && error !== null && key in error) {
    return String((error as Record<string, unknown>)[key])
  }
  return key === 'message' && typeof error === 'string' ? error : ''
}

/** Map any provider error to a WalletError. Already-normalized errors pass through. */
export function normalizeWalletError(error: unknown, operation: WalletOperation): WalletError {
  if (error instanceof WalletError) return error

  const code = field(error, 'code')
  const message = field(error, 'message')
  const text = `${code} ${message}`.toLowerCase()

  const make = (c: WalletErrorCode) => new WalletError(c, operation, walletErrorMessage(c, operation), error)

  // Seeker Connect (SeekerConnectErrorCode)
  switch (code) {
    case 'no-wallet-found':
    case 'not-configured':
    case 'no-activity':
      return make('unavailable')
    case 'association-failed':
      return make('timeout')
    case 'cancelled':
    case 'authorization-declined':
    case 'request-declined':
      return make('rejected')
    case 'session-closed':
      return make('session_lost')
    case 'wallet-error':
      return make(operation === 'sign' ? 'signing_failed' : 'unknown')
  }

  // Mobile Wallet Adapter (SolanaMobileWalletAdapterError / ProtocolError codes)
  switch (code) {
    case 'ERROR_WALLET_NOT_FOUND':
      return make('unavailable')
    case 'ERROR_SESSION_TIMEOUT':
      return make('timeout')
    case 'ERROR_SESSION_CLOSED':
      return make('session_lost')
    case 'ERROR_ASSOCIATION_CANCELLED':
    case '-1': // AUTHORIZATION_FAILED
    case '-3': // NOT_SIGNED
      return make('rejected')
    case '-2': // INVALID_PAYLOADS
    case '-4': // NOT_SUBMITTED
      return make('signing_failed')
  }

  if (/cancel|declin|reject|denied|local association cancelled/.test(text)) return make('rejected')
  if (/no (installed )?wallet|wallet not found|activitynotfound/.test(text)) return make('unavailable')
  if (/timed? ?out|timeout/.test(text)) return make('timeout')
  if (/session (closed|terminated)/.test(text)) return make('session_lost')
  if (operation === 'sign') return make('signing_failed')
  return make('unknown')
}

/** Reject with WalletError('timeout') if the promise does not settle in time. */
export function withWalletTimeout<T>(promise: Promise<T>, ms: number, operation: WalletOperation): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(
      () => reject(new WalletError('timeout', operation, walletErrorMessage('timeout', operation))),
      ms,
    )
  })
  return Promise.race([promise, timeout]).finally(() => clearTimeout(timer))
}

export function isWalletRejection(error: unknown): boolean {
  return error instanceof WalletError && error.code === 'rejected'
}

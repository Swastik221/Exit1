// Wire contract for the EXIT backend. Mirrors backend/internal/domain and
// backend/internal/httpapi — keep both sides in sync (see docs/api.md).
// Token amounts are base-unit integers encoded as strings (u64-safe).

export type Platform = 'android' | 'ios'
export type RiskLevel = 'low' | 'elevated' | 'high' | 'critical'

export type ApiErrorCode =
  'invalid_request' | 'not_found' | 'quote_expired' | 'upstream_failure' | 'not_configured' | 'internal_error'

export interface ApiErrorBody {
  error: { code: ApiErrorCode; message: string }
}

export interface HealthResponse {
  status: 'ok' | 'degraded'
  version: string
  time: string
  database: 'ok' | 'unavailable'
}

export interface ListResponse<T> {
  items: T[]
}

export interface Device {
  id: number
  wallet: string
  pushToken: string
  platform: Platform
  createdAt: string
  updatedAt: string
}

export interface RegisterDeviceRequest {
  wallet: string
  pushToken: string
  platform: Platform
}

export interface WatchedToken {
  wallet: string
  mint: string
  symbol?: string
  name?: string
  createdAt: string
}

export interface Alert {
  id: number
  mint: string
  level: RiskLevel
  reason: string
  createdAt: string
}

export interface ExitQuoteRequest {
  wallet: string
  inputMint: string
  amount: string
  outputMint?: string
  slippageBps?: number
}

export interface ExitQuote {
  quoteId: string
  inputMint: string
  outputMint: string
  inAmount: string
  outAmount: string
  minOutAmount: string
  slippageBps: number
  priceImpactPct: string
  routeLabels: string[]
  expiresAt: string
}

export interface ExitTransactionRequest {
  wallet: string
  quoteId: string
}

/** UNSIGNED transaction built by the backend; must be verified and signed on-device. */
export interface UnsignedExitTransaction {
  quoteId: string
  wallet: string
  transactionBase64: string
  lastValidBlockHeight: number
}

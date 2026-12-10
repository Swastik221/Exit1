// Wire contract for the EXIT backend. Mirrors backend/internal/domain and
// backend/internal/httpapi — keep both sides in sync (see docs/api.md).
// Token amounts are base-unit integers encoded as strings (u64-safe).

export type Platform = 'android' | 'ios'
export type RiskLevel = 'low' | 'elevated' | 'high' | 'critical'

export type ApiErrorCode =
  | 'invalid_request'
  | 'not_found'
  | 'quote_expired'
  | 'transaction_rejected'
  | 'upstream_failure'
  | 'not_configured'
  | 'internal_error'

export interface ApiErrorBody {
  error: { code: ApiErrorCode; message: string }
}

export interface HealthResponse {
  status: 'ok' | 'degraded'
  version: string
  time: string
  database: 'ok' | 'unavailable'
  /** "fcm" = real delivery; "simulated" = backend only logs pushes. */
  push: 'fcm' | 'simulated' | string
  market: 'configured' | 'not_configured'
  demo: boolean
}

export interface ListResponse<T> {
  items: T[]
}

// ---- devices ----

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

// ---- watches & holdings ----

export interface Watch {
  id: number
  wallet: string
  mint: string
  symbol?: string
  name?: string
  createdAt: string
}

/** @deprecated Phase 1 name. */
export type WatchedToken = Watch

export interface CreateWatchRequest {
  wallet: string
  mint: string
}

export interface Holding {
  mint: string
  amount: string
  decimals: number
  uiAmount: string
  tokenProgram: string
  symbol?: string
  name?: string
  watchId?: number
}

export interface HoldingsResponse {
  wallet: string
  items: Holding[]
}

// ---- tokens & alerts ----

export interface Alert {
  id: number
  mint: string
  level: RiskLevel
  reason: string
  createdAt: string
}

export type MarketStatus = 'ok' | 'not_configured' | 'unavailable' | 'no_pools'

export interface Market {
  priceUsd: number
  liquidityUsd: number
  volume24hUsd: number
  priceChange1hPct: number
  buys1h: number
  sells1h: number
  poolCount: number
  topPoolAddress: string
  topPoolDex: string
  observedAt: string
}

export interface TokenDetail {
  mint: string
  symbol?: string
  name?: string
  decimals?: number
  market: Market | null
  marketStatus: MarketStatus
  risk: Alert | null
  alerts: Alert[]
  watch: Watch | null
  demo: boolean
}

// ---- sell ----

export interface SellQuoteRequest {
  wallet: string
  inputMint: string
  amount: string
  outputMint?: string
  slippageBps?: number
}

export interface SellQuote {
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

export interface SellTransactionRequest {
  wallet: string
  quoteId: string
}

/** UNSIGNED transaction built by the backend; must be verified and signed on-device. */
export interface UnsignedSellTransaction {
  quoteId: string
  wallet: string
  transactionBase64: string
  lastValidBlockHeight: number
}

export interface SellSubmitRequest {
  wallet: string
  quoteId: string
  /** Wallet-signed transaction; must be byte-identical (message) to the one EXIT built. */
  signedTransactionBase64: string
}

export type SellStatus = 'submitted' | 'confirmed' | 'finalized' | 'failed'

export interface Sell {
  signature: string
  wallet: string
  quoteId: string
  inputMint: string
  outputMint: string
  inAmount: string
  outAmount: string
  status: SellStatus
  error?: string
  createdAt: string
  updatedAt: string
}

// ---- demo ----

export interface DemoStartResponse {
  mint: string
  watch: Watch
  pushMode: string
  steps: { afterSeconds: number; level: RiskLevel }[]
}

/** @deprecated Phase 1 names. */
export type ExitQuote = SellQuote
export type ExitQuoteRequest = SellQuoteRequest
export type UnsignedExitTransaction = UnsignedSellTransaction

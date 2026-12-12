// Wire contract for the EXIT backend. Mirrors backend/internal/domain and
// backend/internal/httpapi - keep both sides in sync (see docs/api.md).
// Token amounts are base-unit integers encoded as strings (u64-safe).

export type Platform = 'android' | 'ios'
export type RiskLevel = 'low' | 'elevated' | 'high' | 'critical'

export type ApiErrorCode =
  | 'unauthorized'
  | 'forbidden'
  | 'rate_limited'
  | 'no_route'
  | 'acknowledgement_required'
  | 'quote_changed'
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
  /** Market data source: CoinGecko Pro, the free GeckoTerminal API, or none. */
  market: 'coingecko_pro' | 'geckoterminal_public' | 'not_configured' | string
  /** Liquidity engine running. */
  engine: boolean
  /** Wallet sessions required on wallet-scoped routes (Sign-In With Solana). */
  auth: boolean
  demo: boolean
}

export interface ListResponse<T> {
  items: T[]
}

// ---- auth (Sign-In With Solana, M4) ----

export interface AuthChallenge {
  nonce: string
  /** Exact bytes the wallet must sign (UTF-8). Validate before signing. */
  message: string
  issuedAt: string
  expiresAt: string
  domain: string
  uri: string
  chainId: string
}

export interface AuthVerifyRequest {
  wallet: string
  nonce: string
  /** base58 ed25519 signature over the challenge message bytes. */
  signature: string
}

export interface AuthSession {
  token: string
  wallet: string
  expiresAt: string
}

export interface SessionInfo {
  wallet: string
  expiresAt: string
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

/** POST /v1/device {pubkey, fcmToken} -> 204 (build spec contract). */
export interface RegisterDeviceRequest {
  /** Optional with auth: the backend uses the session wallet. */
  pubkey?: string
  /** The native FCM registration token (not an Expo push token). */
  fcmToken: string
  platform?: Platform
}

export interface UnregisterDeviceRequest {
  pushToken: string
}

// ---- watches & holdings ----

export interface Watch {
  id: number
  wallet: string
  mint: string
  symbol?: string
  name?: string
  createdAt: string
  rule?: WatchRule
  /** No alert can fire before this (5 minutes after the watch was made). */
  armedAt?: string
}

/** The one trigger that ships: index falls dropPct below its trailing max over windowMin. */
export interface WatchRule {
  type: 'liquidity_drop'
  dropPct: number
  windowMin: number
}

/** @deprecated Phase 1 name. */
export type WatchedToken = Watch

/** POST /v1/watch {pubkey, mint, rule} -> {watchId, ...} (build spec contract). */
export interface CreateWatchRequest {
  pubkey: string
  mint: string
  rule?: WatchRule
}

/** Modelled cost (price impact + fee, percent) of selling 25%, 50% and all of a position. */
export interface ExitCostPct {
  at25: number
  at50: number
  atFull: number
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
  watched: boolean
  /** Position analytics; null when market data is unavailable. */
  priceUsd: number | null
  valueUsd: number | null
  /** 0..100 = min(100, 100 x safeSizeUsd / valueUsd). Never the raw liquidity index. */
  thickness: number | null
  /** Largest sell that costs under 2%. */
  safeSizeUsd: number | null
  exitCostPct: ExitCostPct | null
  /** The synthetic demo position. */
  demo?: boolean
}

export interface HoldingsResponse {
  wallet: string
  asOf: string
  items: Holding[]
  attribution: string
  /** Set while the demo position is shown: mandatory banner text. */
  demoLabel?: string
}

// ---- tokens & alerts ----

export interface Alert {
  id: number
  mint: string
  level: RiskLevel
  reason: string
  createdAt: string
  watchId?: number
  /** "engine" (real data) or "demo" (replayed data, reason starts with "[Demo]"). */
  source: 'engine' | 'demo' | string
  kind?: 'threshold_crossing' | 'sudden_withdrawal' | 'repeated_deterioration' | 'sustained_drain' | string
  /** The measurements the alert was based on (withdrawal per window, liquidity, observedAt, ...). */
  measurements?: Record<string, unknown>
  /** Market observation time the alert refers to. */
  observedAt?: string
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
  /** M3 liquidity intelligence; null when the engine is not running. */
  intelligence: Intelligence | null
  priceUsd: number | null
  safeSizeUsd: number | null
  /** Verdict evidence; each row names the CoinGecko field behind it. */
  rows: VerdictRow[]
  pools: { dex: string; address: string; reserveUsd: number }[]
  attribution: string
  demoLabel?: string
}

export interface VerdictRow {
  key: string
  label: string
  value: string
  severity: 'ok' | 'warn' | 'alarm' | 'unknown'
  /** CoinGecko endpoint and attribute, shown as a caption. */
  field: string
}

// ---- liquidity intelligence (M3, docs/intelligence.md) ----
// Percentages are percent units (12.5 = 12.5%). null = not computable from available data.

export type RiskStatus = 'normal' | 'elevated' | 'significant' | 'critical' | 'insufficient_data' | 'stale_data'

export interface WindowChange {
  window: '5m' | '15m' | '1h'
  /** Price-adjusted liquidity removed (negative = added). */
  withdrawalPct: number | null
  /** Raw USD reserve change, includes the price effect. */
  nominalChangePct: number | null
  priceChangePct: number | null
  /** Share of earlier liquidity matched now (0..1). */
  coverage: number | null
  comparedAt: string | null
  insufficientReason?: string
}

export interface ExitEstimate {
  sizeUsd: number
  slippagePct: number
  costPct: number
  costUsd: number
}

export interface Intelligence {
  mint: string
  computedAt: string
  freshness: {
    status: 'fresh' | 'stale' | 'missing'
    lastObservedAt: string | null
    ageSeconds: number | null
    staleAfterSeconds: number
  }
  liquidity: {
    usd: number
    tokenSideUsd: number
    priceUsd: number | null
    poolCount: number
    missingInLatest: string[]
    excludedPools: { poolAddress: string; reason: string }[]
    topPoolAddress: string
    topPoolDex: string
    buys1h: number | null
    sells1h: number | null
    volume24hUsd: number | null
  }
  trend: WindowChange[]
  abnormalWithdrawal: {
    zScore: number | null
    abnormal: boolean
    samplesUsed: number
    baselineMeanPct: number | null
    baselineStdevPct: number | null
  }
  priceVsLiquidity:
    | 'stable'
    | 'liquidity_removed'
    | 'liquidity_removed_with_price_drop'
    | 'price_decline_without_liquidity_removal'
    | 'liquidity_added'
    | 'unknown'
  exit: {
    feeBps: number
    feeAssumed: boolean
    estimates: ExitEstimate[]
    safeExitUsd: number | null
    safeExitTokens: number | null
    maxCostPct: number
    model: string
  }
  stabilityScore: number | null
  iceThickness: number | null
  iceLabel: 'thick' | 'firm' | 'thin' | 'cracking' | 'unknown'
  classification: {
    status: RiskStatus
    level?: RiskLevel
    explanation: string[]
    signals: string[]
  }
  /** M4: how far this can be trusted. Does not change the classification rules. */
  dataQuality: {
    confidence: 'high' | 'medium' | 'low' | 'none'
    score: number
    poolCoverage: number | null
    windowsAvailable: number
    reasons: string[]
  }
  source: string
  demo: boolean
  disclaimer: string
}

// ---- sell ----

/** POST /v1/sell/quote {pubkey, mint, amountRaw} (build spec contract). */
export interface SellQuoteRequest {
  pubkey: string
  mint: string
  /** Base units of the token to sell. */
  amountRaw: string
  /** The alert the user is acting on, recorded on the sell. */
  alertId?: number
}

export interface SellQuote {
  quoteId: string
  inputMint: string
  outputMint: string
  inAmount: string
  outAmount: string
  minOutAmount: string
  slippageBps: number
  /** Why the backend chose this tolerance (derived from the modelled exit cost). */
  slippageReason?: string
  priceImpactPct: string
  routeLabels: string[]
  expiresAt: string
  /** M4: when the quote was obtained and from which slot. */
  quotedAt: string
  contextSlot: number
  routes: QuoteRoute[]
  assessment: QuoteAssessment | null
  /** The quote is an executable estimate, never a guaranteed price. */
  disclaimer: string
  /** Expected USDC out in UI units; null when the output is not USDC. */
  outUsdc: number | null
  /** "Raydium > Orca" */
  routeLabel: string
  /**
   * UNSIGNED versioned transaction built at tap time, fee payer = the wallet.
   * Verified on-device, then signed AND sent by the wallet.
   */
  unsignedTxBase64: string
  /** The transaction is dead after this block height. */
  lastValidBlockHeight: number
}

export interface QuoteRoute {
  label: string
  ammKey: string
  percent: number
  inAmount: string
  outAmount: string
  feeAmount?: string
  feeMint?: string
}

export interface QuoteWarning {
  code:
    | 'high_price_impact'
    | 'extreme_price_impact'
    | 'high_exit_cost'
    | 'model_underestimate'
    | 'liquidity_risk'
    | 'market_data_unavailable'
    | 'prices_unavailable'
    | string
  message: string
  requiresAcknowledgement: boolean
}

export interface QuoteAssessment {
  inputUsd: number | null
  outputUsd: number | null
  quotedCostPct: number | null
  priceImpactPct: number | null
  /** EXIT's pool-model estimate for the same size (context only). */
  engineCostPct: number | null
  divergencePct: number | null
  riskStatus?: RiskStatus
  warnings: QuoteWarning[]
  requiresAcknowledgement: boolean
  pricesUnavailable: boolean
}

/** POST /v1/sell/submit {quoteId, signature} -> 202: the wallet already sent it; this records it. */
export interface SellSubmitRequest {
  quoteId: string
  /** base58 signature returned by the wallet's signAndSendTransactions. */
  signature: string
  pubkey: string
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
  /** "wallet" (the wallet submitted) | "relay" (EXIT relayed). */
  source: 'wallet' | 'relay' | string
  alertId?: number
  /** Landed without error. */
  confirmed: boolean
  slot?: number
  soldTokens?: number
  /** USDC that actually arrived, read from the confirmed transaction. */
  outUsdc: number | null
  repriceDueAt?: string
  valueLaterUsd?: number
  savedUsd?: number
}

// ---- demo ----

export interface DemoStartResponse {
  mint: string
  symbol: string
  /** Mandatory disclosure, shown as a persistent banner. */
  label: string
  watch: Watch
  pushMode: string
  steps: { afterSeconds: number; lpRemaining: number }[]
}

/** @deprecated Phase 1 names. */
export type ExitQuote = SellQuote
export type ExitQuoteRequest = SellQuoteRequest

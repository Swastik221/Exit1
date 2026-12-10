// Wire contract for the EXIT backend. Mirrors backend/internal/domain and
// backend/internal/httpapi — keep both sides in sync (see docs/api.md).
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

export interface RegisterDeviceRequest {
  /** Optional with auth: the backend uses the session wallet. */
  wallet?: string
  pushToken: string
  platform: Platform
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
  /** "engine" (real data) or "demo" (simulated, reason starts with "[Demo] Simulated:"). */
  source: 'engine' | 'demo' | string
  kind?: 'threshold_crossing' | 'sudden_withdrawal' | 'repeated_deterioration' | 'sustained_drain' | string
  /** The measurements the alert was based on (withdrawal per window, liquidity, observedAt, …). */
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
  /** M4: when the quote was obtained and from which slot. */
  quotedAt: string
  contextSlot: number
  routes: QuoteRoute[]
  assessment: QuoteAssessment | null
  /** The quote is an executable estimate, never a guaranteed price. */
  disclaimer: string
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

export interface SellTransactionRequest {
  wallet: string
  quoteId: string
  /** Required (true) when the quote's assessment requires acknowledgement; set only after the user confirms. */
  acknowledgeWarnings?: boolean
}

/** UNSIGNED transaction built by the backend; must be verified and signed on-device. */
export interface UnsignedSellTransaction {
  quoteId: string
  wallet: string
  transactionBase64: string
  lastValidBlockHeight: number
  /** M5: built from the REVIEWED quote — this is the reviewed minimum, enforced on-chain. */
  minOutAmount: string
  /** M5: fresh Jupiter estimate obtained just before building (re-validation). */
  revalidatedOutAmount: string
  revalidatedAt: string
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

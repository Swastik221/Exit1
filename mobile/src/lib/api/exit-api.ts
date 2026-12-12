import { apiRequest } from '@/lib/api/http-client'
import type {
  Alert,
  AuthChallenge,
  AuthSession,
  AuthVerifyRequest,
  SessionInfo,
  UnregisterDeviceRequest,
  CreateWatchRequest,
  DemoStartResponse,
  HealthResponse,
  HoldingsResponse,
  ListResponse,
  RegisterDeviceRequest,
  Sell,
  SellQuote,
  SellQuoteRequest,
  SellSubmitRequest,
  TokenDetail,
  Watch,
} from '@/lib/api/types'

const enc = encodeURIComponent

/** Typed EXIT backend endpoints (docs/api.md). Pure functions: no React, no state. */
export const exitApi = {
  health: (signal?: AbortSignal) => apiRequest<HealthResponse>('/healthz', { signal, timeoutMs: 5_000 }),

  authChallenge: (wallet: string) =>
    apiRequest<AuthChallenge>('/v1/auth/challenge', { method: 'POST', body: { wallet } }),

  authVerify: (req: AuthVerifyRequest) => apiRequest<AuthSession>('/v1/auth/verify', { method: 'POST', body: req }),

  authSession: (signal?: AbortSignal) => apiRequest<SessionInfo>('/v1/auth/session', { signal }),

  authLogout: () => apiRequest<void>('/v1/auth/logout', { method: 'POST' }),

  registerDevice: (req: RegisterDeviceRequest) => apiRequest<void>('/v1/device', { method: 'POST', body: req }),

  unregisterDevice: (req: UnregisterDeviceRequest) => apiRequest<void>('/v1/device', { method: 'DELETE', body: req }),

  holdings: (wallet: string, signal?: AbortSignal) =>
    apiRequest<HoldingsResponse>(`/v1/wallet/${enc(wallet)}/holdings`, { signal, timeoutMs: 15_000 }),

  watches: (wallet: string, signal?: AbortSignal) =>
    apiRequest<ListResponse<Watch>>(`/v1/wallet/${enc(wallet)}/watches`, { signal }),

  alerts: (wallet: string, signal?: AbortSignal) =>
    apiRequest<ListResponse<Alert>>(`/v1/wallet/${enc(wallet)}/alerts?limit=50`, { signal }),

  /** alertId: opened from that alert's notification (the backend records the tap). */
  token: (mint: string, wallet: string | null, signal?: AbortSignal, alertId?: number) => {
    const q = [wallet ? `wallet=${enc(wallet)}` : '', alertId ? `alertId=${alertId}` : ''].filter(Boolean).join('&')
    return apiRequest<TokenDetail>(`/v1/token/${enc(mint)}${q ? `?${q}` : ''}`, { signal, timeoutMs: 15_000 })
  },

  createWatch: (req: CreateWatchRequest) => apiRequest<Watch>('/v1/watch', { method: 'POST', body: req }),

  deleteWatch: (watchId: number, wallet: string) =>
    apiRequest<void>(`/v1/watch/${watchId}?wallet=${enc(wallet)}`, { method: 'DELETE' }),

  sellQuote: (req: SellQuoteRequest) =>
    apiRequest<SellQuote>('/v1/sell/quote', { method: 'POST', body: req, timeoutMs: 20_000 }),

  sellSubmit: (req: SellSubmitRequest) =>
    apiRequest<Sell>('/v1/sell/submit', { method: 'POST', body: req, timeoutMs: 30_000 }),

  sellStatus: (signature: string, signal?: AbortSignal) => apiRequest<Sell>(`/v1/sell/${enc(signature)}`, { signal }),

  demoStart: (wallet: string) =>
    apiRequest<DemoStartResponse>('/v1/demo/start', { method: 'POST', body: { pubkey: wallet } }),
}

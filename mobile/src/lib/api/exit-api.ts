import { apiRequest } from '@/lib/api/http-client'
import type {
  Alert,
  Device,
  ExitQuote,
  ExitQuoteRequest,
  ExitTransactionRequest,
  HealthResponse,
  ListResponse,
  RegisterDeviceRequest,
  UnsignedExitTransaction,
  WatchedToken,
} from '@/lib/api/types'

const wallet = (address: string) => `/v1/wallets/${encodeURIComponent(address)}`

/** Typed EXIT backend endpoints. Pure functions: no React, no state. */
export const exitApi = {
  health: (signal?: AbortSignal) => apiRequest<HealthResponse>('/healthz', { signal, timeoutMs: 5_000 }),

  registerDevice: (req: RegisterDeviceRequest) => apiRequest<Device>('/v1/devices', { method: 'POST', body: req }),

  watchlist: (address: string, signal?: AbortSignal) =>
    apiRequest<ListResponse<WatchedToken>>(`${wallet(address)}/watchlist`, { signal }),

  addToWatchlist: (address: string, mint: string) =>
    apiRequest<WatchedToken>(`${wallet(address)}/watchlist`, { method: 'POST', body: { mint } }),

  removeFromWatchlist: (address: string, mint: string) =>
    apiRequest<void>(`${wallet(address)}/watchlist/${encodeURIComponent(mint)}`, { method: 'DELETE' }),

  alerts: (address: string, signal?: AbortSignal) =>
    apiRequest<ListResponse<Alert>>(`${wallet(address)}/alerts?limit=50`, { signal }),

  exitQuote: (req: ExitQuoteRequest) => apiRequest<ExitQuote>('/v1/exit/quote', { method: 'POST', body: req }),

  exitTransaction: (req: ExitTransactionRequest) =>
    apiRequest<UnsignedExitTransaction>('/v1/exit/transaction', { method: 'POST', body: req, timeoutMs: 20_000 }),
}

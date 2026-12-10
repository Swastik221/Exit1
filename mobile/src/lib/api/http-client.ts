import { clearSession, currentSession } from '@/lib/auth/session-store'
import { env } from '@/lib/config/env'
import type { ApiErrorBody, ApiErrorCode } from '@/lib/api/types'

/** Every failed backend call rejects with ApiError, so UI code handles one shape. */
export class ApiError extends Error {
  constructor(
    readonly code: ApiErrorCode | 'network_error' | 'timeout' | 'bad_response',
    message: string,
    readonly status?: number,
  ) {
    super(message)
    this.name = 'ApiError'
  }
}

export function isApiError(error: unknown, code?: ApiError['code']): error is ApiError {
  return error instanceof ApiError && (code === undefined || error.code === code)
}

interface RequestOptions {
  method?: 'GET' | 'POST' | 'DELETE'
  body?: unknown
  signal?: AbortSignal
  timeoutMs?: number
}

export async function apiRequest<T>(
  path: string,
  { method = 'GET', body, signal, timeoutMs = 10_000 }: RequestOptions = {},
): Promise<T> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), timeoutMs)
  const onAbort = () => controller.abort()
  signal?.addEventListener('abort', onAbort)

  let response: Response
  try {
    response = await fetch(`${env.exitApiUrl}${path}`, {
      method,
      headers: {
        Accept: 'application/json',
        ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
        ...(currentSession() ? { Authorization: `Bearer ${currentSession()!.token}` } : {}),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: controller.signal,
    })
  } catch {
    if (controller.signal.aborted && !signal?.aborted) {
      throw new ApiError('timeout', `EXIT backend did not respond within ${timeoutMs / 1000}s`)
    }
    throw new ApiError('network_error', `Cannot reach EXIT backend at ${env.exitApiUrl}`)
  } finally {
    clearTimeout(timer)
    signal?.removeEventListener('abort', onAbort)
  }

  if (response.status === 204) {
    return undefined as T
  }

  let json: unknown
  try {
    json = await response.json()
  } catch {
    throw new ApiError('bad_response', `EXIT backend returned non-JSON (HTTP ${response.status})`, response.status)
  }

  if (!response.ok) {
    const err = (json as Partial<ApiErrorBody>)?.error
    if (response.status === 401 && currentSession()) {
      void clearSession() // expired or revoked: the UI will ask the user to sign in again
    }
    throw new ApiError(err?.code ?? 'internal_error', err?.message ?? `HTTP ${response.status}`, response.status)
  }
  return json as T
}

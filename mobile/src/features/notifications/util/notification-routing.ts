import { isAddress } from '@solana/kit'

// Pure routing logic for notification payloads (unit-tested with node --test).
// Payload contract (backend push data; FCM data values are strings):
//   { type: 'risk_alert', mint, alertId, level, watchId?, thicknessBefore?, thicknessAfter?, dropPct?, demo? }

export interface RiskAlertPayload {
  type: 'risk_alert'
  mint: string
  alertId: number | null
  level: string | null
  /** Position thickness (0-100) before and after the drop, when the backend knew the position. */
  thicknessBefore: number | null
  thicknessAfter: number | null
  dropPct: number | null
}

function num(v: unknown, min: number, max: number): number | null {
  if (v === undefined || v === null || v === '') return null
  const n = Number(v)
  return Number.isFinite(n) && n >= min && n <= max ? n : null
}

/** Validate an untrusted notification data payload. Returns null if it is not a usable risk alert. */
export function parseRiskAlertPayload(data: unknown): RiskAlertPayload | null {
  if (typeof data !== 'object' || data === null) return null
  const d = data as Record<string, unknown>
  if (d.type !== 'risk_alert') return null
  const mint = typeof d.mint === 'string' ? d.mint.trim() : ''
  if (!isAddress(mint)) return null
  const alertId = Number(d.alertId)
  return {
    type: 'risk_alert',
    mint,
    alertId: Number.isInteger(alertId) && alertId > 0 ? alertId : null,
    level: typeof d.level === 'string' ? d.level : null,
    thicknessBefore: num(d.thicknessBefore, 0, 100),
    thicknessAfter: num(d.thicknessAfter, 0, 100),
    dropPct: num(d.dropPct, 0, 100),
  }
}

export type TokenRoute = {
  pathname: '/token/[mint]'
  params: { mint: string; alertId?: string; from?: string }
}

/**
 * Expo Router destination for a notification, or null to stay where we are.
 * `from` carries the thickness before the drop, so the ice can visibly crack
 * from there to the current value when the screen opens.
 */
export function routeForNotificationData(data: unknown): TokenRoute | null {
  const payload = parseRiskAlertPayload(data)
  if (!payload) return null
  const params: TokenRoute['params'] = { mint: payload.mint }
  if (payload.alertId) params.alertId = String(payload.alertId)
  if (payload.alertId && payload.thicknessBefore != null) params.from = String(payload.thicknessBefore)
  return { pathname: '/token/[mint]', params }
}

/**
 * De-duplicates responses so a cold-start response and the live listener do
 * not navigate twice for the same tap.
 */
export function createResponseDeduper() {
  const seen = new Set<string>()
  return (identifier: string | undefined | null): boolean => {
    if (!identifier) return true
    if (seen.has(identifier)) return false
    seen.add(identifier)
    return true
  }
}

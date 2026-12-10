import { isAddress } from '@solana/kit'

// Pure routing logic for notification payloads (unit-tested with node --test).
// Payload contract (backend/internal/push.Message.data):
//   { type: 'risk_alert', mint: <base58>, alertId: '<int>', level: 'low'|'elevated'|'high'|'critical' }

export interface RiskAlertPayload {
  type: 'risk_alert'
  mint: string
  alertId: number | null
  level: string | null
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
  }
}

/** Expo Router destination for a notification, or null to stay where we are. */
export function routeForNotificationData(
  data: unknown,
): { pathname: '/token/[mint]'; params: { mint: string; alertId?: string } } | null {
  const payload = parseRiskAlertPayload(data)
  if (!payload) return null
  return {
    pathname: '/token/[mint]',
    params: payload.alertId ? { mint: payload.mint, alertId: String(payload.alertId) } : { mint: payload.mint },
  }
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

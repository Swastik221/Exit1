/** Display formatting. Pure: imported by node tests (relative .ts imports only). */

export function usd(n: number | null | undefined): string {
  if (n == null || !Number.isFinite(n)) return '-'
  if (n === 0) return '$0'
  const abs = Math.abs(n)
  if (abs >= 1_000_000) return `$${(n / 1_000_000).toFixed(2)}M`
  if (abs >= 10_000) return `$${Math.round(n).toLocaleString('en-US')}`
  if (abs >= 1) return `$${n.toLocaleString('en-US', { maximumFractionDigits: 2, minimumFractionDigits: 2 })}`
  if (abs >= 0.01) return `$${n.toFixed(2)}`
  return '<$0.01'
}

export function pct(n: number | null | undefined, digits = 1): string {
  if (n == null || !Number.isFinite(n)) return '-'
  if (n >= 99.95) return '100%'
  return `${n < 10 ? n.toFixed(digits) : Math.round(n)}%`
}

/**
 * The one line under each holding (build spec copy rules: cold, factual).
 * "Solid. You can exit all of it under 2%." when the whole position fits.
 */
export function exitLine(valueUsd: number | null, safeSizeUsd: number | null): string {
  if (valueUsd == null || safeSizeUsd == null) return 'No market data for this token yet.'
  if (safeSizeUsd >= valueUsd) return 'Solid. You can exit all of it under 2%.'
  return `You can exit ${usd(safeSizeUsd)} of ${usd(valueUsd)} under 2%.`
}

/** Position thickness = min(100, 100 x safe / value); null when unknown. */
export function positionThickness(valueUsd: number | null, safeSizeUsd: number | null): number | null {
  if (valueUsd == null || safeSizeUsd == null) return null
  if (valueUsd <= 0) return 100
  return Math.round(Math.min(100, (100 * safeSizeUsd) / valueUsd) * 10) / 10
}

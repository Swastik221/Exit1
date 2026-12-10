// Pure base-unit amount helpers (unit-tested with node --test).

/** Portion of a base-unit amount, rounded down. percent in 1..100. */
export function portionOfAmount(amount: string, percent: number): string {
  if (!/^\d+$/.test(amount)) throw new Error('amount must be a base-unit integer string')
  if (!Number.isInteger(percent) || percent < 1 || percent > 100) throw new Error('percent must be 1..100')
  return ((BigInt(amount) * BigInt(percent)) / 100n).toString()
}

/** Format a base-unit amount with decimals, trimming trailing zeros. */
export function formatUnits(amount: string, decimals: number, maxFractionDigits = 6): string {
  if (!/^\d+$/.test(amount)) return amount
  const value = BigInt(amount)
  const base = 10n ** BigInt(decimals)
  const whole = value / base
  let fraction = (value % base).toString().padStart(decimals, '0').slice(0, maxFractionDigits)
  fraction = fraction.replace(/0+$/, '')
  return fraction ? `${whole.toLocaleString('en-US')}.${fraction}` : whole.toLocaleString('en-US')
}

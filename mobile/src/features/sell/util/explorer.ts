import { isSignature } from '@solana/kit'

// Pure (unit-tested with node --test).

/** Sells always execute on Solana mainnet (Jupiter routes mainnet liquidity). */
export type ExplorerNetwork = 'mainnet' | 'devnet'

/**
 * Solscan link for a transaction signature, or null if the value is not a
 * valid base58 64-byte signature (never link to something we did not verify).
 * Mainnet is explicit in the call even though Solscan defaults to it.
 */
export function explorerTxUrl(signature: string, network: ExplorerNetwork = 'mainnet'): string | null {
  if (typeof signature !== 'string' || !isSignature(signature)) {
    return null
  }
  const base = `https://solscan.io/tx/${signature}`
  return network === 'mainnet' ? base : `${base}?cluster=${network}`
}

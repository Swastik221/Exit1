import { createSolanaRpc } from '@solana/kit'
import { useQuery } from '@tanstack/react-query'
import { useCallback, useRef, useState } from 'react'

import { useExitWallet } from '@/features/exit-wallet/data-access/exit-wallet-provider'
import {
  UnsafeTransactionError,
  verifyUnsignedExitTransaction,
} from '@/features/exit-wallet/util/verify-unsigned-transaction'
import { WalletError } from '@/features/exit-wallet/util/wallet-errors'
import { exitKeys } from '@/features/exit/data-access/exit-queries'
import { exitApi } from '@/lib/api/exit-api'
import { ApiError } from '@/lib/api/http-client'
import type { Sell, SellQuote } from '@/lib/api/types'
import { env } from '@/lib/config/env'

const rpc = createSolanaRpc(env.solanaRpcUrl)

/**
 * Sell state machine (build spec flow). The backend returns the UNSIGNED
 * transaction with the quote, built at tap time. The ONLY path to the wallet
 * is approve(), called from an explicit user tap: the transaction is verified
 * on-device, then the wallet signs AND sends it (signAndSendTransactions) and
 * shows its own approval UI. The signature is then recorded with the backend,
 * which confirms it and computes what arrived. Nothing is signed automatically.
 */
export type SellStep =
  | { step: 'idle' }
  | { step: 'quoting' }
  | { step: 'review'; quote: SellQuote }
  | { step: 'awaiting_wallet'; quote: SellQuote } // wallet UI is open
  | { step: 'recording'; quote: SellQuote; signature: string }
  | { step: 'sent'; quote: SellQuote; signature: string; sell: Sell | null } // sell=null: sent but not recorded
  | { step: 'error'; message: string; quote?: SellQuote; retryable: boolean }

function describe(error: unknown): { message: string; retryable: boolean } {
  if (error instanceof UnsafeTransactionError) {
    return { message: `Blocked for your safety: ${error.message}`, retryable: error.reason === 'expired' }
  }
  if (error instanceof WalletError) {
    return { message: error.message, retryable: error.code !== 'unavailable' }
  }
  if (error instanceof ApiError && error.code === 'no_route') {
    return { message: error.message, retryable: true }
  }
  if (error instanceof ApiError && (error.code === 'network_error' || error.code === 'timeout')) {
    return { message: `${error.message}. Nothing was signed; check your connection and start over.`, retryable: true }
  }
  if (error instanceof ApiError) {
    return { message: error.message, retryable: error.code !== 'invalid_request' }
  }
  return { message: error instanceof Error ? error.message : 'Unexpected error', retryable: true }
}

export function useSellFlow(mint: string, alertId?: number) {
  const wallet = useExitWallet()
  const [state, setState] = useState<SellStep>({ step: 'idle' })
  const busy = useRef(false)
  // Wallet that requested the current quote (the backend binds quotes and their transactions to it).
  const quoteWallet = useRef<string | null>(null)
  const lastAmount = useRef<string | null>(null)
  const refreshing = useRef(false)

  const fetchQuote = useCallback(
    (address: string, amountRaw: string) =>
      exitApi.sellQuote({ pubkey: address, mint, amountRaw, ...(alertId ? { alertId } : {}) }),
    [alertId, mint],
  )

  const getQuote = useCallback(
    async (amountRaw: string) => {
      if (!wallet.address) return
      lastAmount.current = amountRaw
      setState({ step: 'quoting' })
      try {
        const quote = await fetchQuote(wallet.address, amountRaw)
        quoteWallet.current = wallet.address
        setState({ step: 'review', quote })
      } catch (error) {
        setState({ step: 'error', ...describe(error) })
      }
    },
    [fetchQuote, wallet.address],
  )

  /**
   * Silent refresh while the user is reading (a blockhash lives ~60-90s): the
   * sheet stays on review and the new quote and transaction replace the old
   * ones. A new quote starts unacknowledged (acknowledgement is per quote id).
   * A failed refresh keeps the current quote; approve() refuses expired ones.
   */
  const refreshQuote = useCallback(async () => {
    if (state.step !== 'review' || !wallet.address || !lastAmount.current || refreshing.current || busy.current) return
    refreshing.current = true
    try {
      const quote = await fetchQuote(wallet.address, lastAmount.current)
      quoteWallet.current = wallet.address
      setState((s) => (s.step === 'review' ? { step: 'review', quote } : s))
    } catch {
      // keep the current quote
    } finally {
      refreshing.current = false
    }
  }, [fetchQuote, state.step, wallet.address])

  /**
   * Called ONLY from the user's explicit "Get off the ice" tap. When the
   * quote's assessment requires acknowledgement, acknowledgedWarnings must be
   * true (the user explicitly confirmed the warnings).
   */
  const approve = useCallback(
    async (acknowledgedWarnings = false) => {
      if (state.step !== 'review' || !wallet.address || busy.current) return
      busy.current = true
      const { quote } = state
      const address = wallet.address
      try {
        if (Date.parse(quote.expiresAt) <= Date.now()) {
          throw new ApiError('quote_expired', 'Quote expired; get a new quote')
        }
        if (quoteWallet.current !== address) {
          throw new ApiError('forbidden', 'The connected wallet changed since this quote; get a new quote')
        }
        if (quote.assessment?.requiresAcknowledgement && !acknowledgedWarnings) {
          throw new ApiError('acknowledgement_required', 'Confirm the warnings on this quote first')
        }
        // Verify before handing anything to the wallet: fee payer is this wallet,
        // no other signer, unsigned, not a durable nonce, and still valid.
        const currentBlockHeight = await rpc.getBlockHeight({ commitment: 'confirmed' }).send()
        const verified = verifyUnsignedExitTransaction({
          transactionBase64: quote.unsignedTxBase64,
          wallet: address,
          lastValidBlockHeight: BigInt(quote.lastValidBlockHeight),
          currentBlockHeight,
        })

        setState({ step: 'awaiting_wallet', quote })
        // The wallet signs AND submits (and retries). minContextSlot: the slot
        // Jupiter quoted at, so the wallet's RPC is not behind the route.
        const signature = await wallet.signAndSendTransaction(verified.bytes, quote.contextSlot)

        // From here the transaction is on its way: never report "nothing was signed".
        setState({ step: 'recording', quote, signature })
        try {
          const sell = await exitApi.sellSubmit({ quoteId: quote.quoteId, signature, pubkey: address })
          setState({ step: 'sent', quote, signature, sell })
        } catch {
          setState({ step: 'sent', quote, signature, sell: null })
        }
      } catch (error) {
        setState({ step: 'error', quote, ...describe(error) })
      } finally {
        busy.current = false
      }
    },
    [state, wallet],
  )

  const reset = useCallback(() => setState({ step: 'idle' }), [])

  return { state, getQuote, refreshQuote, approve, reset }
}

/** Polls a recorded sell until it settles (slot known) or fails. */
export function useSellStatus(signature: string | null) {
  return useQuery({
    queryKey: exitKeys.sell(signature ?? ''),
    queryFn: ({ signal }) => exitApi.sellStatus(signature!, signal),
    enabled: !!signature,
    refetchInterval: (query) => {
      const s = query.state.data
      return s?.status === 'failed' || s?.slot != null ? false : 2_000
    },
  })
}

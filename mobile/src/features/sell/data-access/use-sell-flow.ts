import { createSolanaRpc, getBase64Decoder } from '@solana/kit'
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
 * Sell state machine. The ONLY path to a wallet signature is approve(), which
 * the UI calls from an explicit user tap on the review screen. The wallet then
 * shows its own approval UI; nothing is ever signed automatically.
 */
export type SellStep =
  | { step: 'idle' }
  | { step: 'quoting' }
  | { step: 'review'; quote: SellQuote }
  | { step: 'preparing'; quote: SellQuote } // build + verify
  | { step: 'awaiting_wallet'; quote: SellQuote } // wallet UI is open
  | { step: 'submitting'; quote: SellQuote }
  | { step: 'submitted'; quote: SellQuote; sell: Sell }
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
  if (error instanceof ApiError && error.code === 'quote_changed') {
    return { message: `The market moved: ${error.message}. Nothing was signed.`, retryable: true }
  }
  if (error instanceof ApiError && (error.code === 'network_error' || error.code === 'timeout')) {
    return { message: `${error.message}. Nothing was signed; check your connection and start over.`, retryable: true }
  }
  if (error instanceof ApiError) {
    return { message: error.message, retryable: error.code !== 'invalid_request' }
  }
  return { message: error instanceof Error ? error.message : 'Unexpected error', retryable: true }
}

export function useSellFlow(mint: string) {
  const wallet = useExitWallet()
  const [state, setState] = useState<SellStep>({ step: 'idle' })
  const busy = useRef(false)
  // Wallet that requested the current quote (the backend binds quotes to it too).
  const quoteWallet = useRef<string | null>(null)

  const getQuote = useCallback(
    async (amount: string) => {
      if (!wallet.address) return
      setState({ step: 'quoting' })
      try {
        const quote = await exitApi.sellQuote({ wallet: wallet.address, inputMint: mint, amount })
        quoteWallet.current = wallet.address
        setState({ step: 'review', quote })
      } catch (error) {
        setState({ step: 'error', ...describe(error) })
      }
    },
    [mint, wallet.address],
  )

  /**
   * Called ONLY from the user's explicit "Approve in wallet" tap.
   * acknowledgedWarnings is true only if the user also explicitly confirmed
   * the quote's warnings (required by the backend for high-impact quotes).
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
        setState({ step: 'preparing', quote })
        const unsigned = await exitApi.sellTransaction({
          wallet: address,
          quoteId: quote.quoteId,
          acknowledgeWarnings: acknowledgedWarnings || undefined,
        })
        // The transaction must enforce exactly the minimum the user reviewed.
        if (unsigned.minOutAmount !== quote.minOutAmount || unsigned.quoteId !== quote.quoteId) {
          throw new UnsafeTransactionError('malformed', 'Built transaction does not match the reviewed quote')
        }
        const currentBlockHeight = await rpc.getBlockHeight({ commitment: 'confirmed' }).send()
        const verified = verifyUnsignedExitTransaction({
          transactionBase64: unsigned.transactionBase64,
          wallet: address,
          lastValidBlockHeight: BigInt(unsigned.lastValidBlockHeight),
          currentBlockHeight,
        })

        setState({ step: 'awaiting_wallet', quote })
        const signed = await wallet.signTransaction(verified.bytes)

        setState({ step: 'submitting', quote })
        const sell = await exitApi.sellSubmit({
          wallet: address,
          quoteId: quote.quoteId,
          signedTransactionBase64: getBase64Decoder().decode(signed),
        })
        setState({ step: 'submitted', quote, sell })
      } catch (error) {
        setState({ step: 'error', quote, ...describe(error) })
      } finally {
        busy.current = false
      }
    },
    [state, wallet],
  )

  const reset = useCallback(() => setState({ step: 'idle' }), [])

  return { state, getQuote, approve, reset }
}

/** Polls a submitted sell until it is finalized or failed. */
export function useSellStatus(signature: string | null) {
  return useQuery({
    queryKey: exitKeys.sell(signature ?? ''),
    queryFn: ({ signal }) => exitApi.sellStatus(signature!, signal),
    enabled: !!signature,
    refetchInterval: (query) => {
      const status = query.state.data?.status
      return status === 'finalized' || status === 'failed' ? false : 2_000
    },
  })
}

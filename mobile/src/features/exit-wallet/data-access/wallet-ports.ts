import { getBase58Decoder, getTransactionDecoder, getTransactionEncoder } from '@solana/kit'
import type { useMobileWallet } from '@wallet-ui/react-native-kit'

import {
  seekerConnect,
  seekerDisconnect,
  seekerRestore,
  seekerSignAndSendTransaction,
  seekerSignMessage,
  seekerSignTransaction,
} from '@/features/exit-wallet/data-access/seeker-connect'
import { extractMessageSignature } from '@/features/auth/util/siws'
import {
  normalizeWalletError,
  type WalletOperation,
  withWalletTimeout,
} from '@/features/exit-wallet/util/wallet-errors'

export type WalletSource = 'seeker-connect' | 'mobile-wallet-adapter'

/**
 * The single interface both wallet providers implement. App code only ever
 * sees this (through useExitWallet). Every method rejects with WalletError.
 * Private keys stay in the wallet app: we only pass bytes in and get
 * signatures/signed bytes back.
 */
export interface WalletProviderPort {
  readonly source: WalletSource
  /** Previously authorized address without launching the wallet, or null. */
  restore(): Promise<string | null>
  /** Launch the wallet and authorize; resolves to the base58 address. */
  connect(): Promise<string>
  /** Forget the authorization. */
  disconnect(): Promise<void>
  /** Ask the wallet to sign a serialized transaction. User approves in the wallet UI. */
  signTransaction(transaction: Uint8Array): Promise<Uint8Array>
  /**
   * Ask the wallet to sign AND submit a serialized transaction (MWA
   * signAndSendTransactions). The wallet submits and retries; resolves to the
   * base58 transaction signature.
   */
  signAndSendTransaction(transaction: Uint8Array, minContextSlot: number): Promise<string>
  /** Ask the wallet to sign an off-chain message (Sign-In With Solana). Returns the 64-byte signature. */
  signMessage(address: string, message: Uint8Array): Promise<Uint8Array>
}

/** Waiting longer than this for the wallet UI is treated as a timeout. */
export const CONNECT_TIMEOUT_MS = 90_000
export const SIGN_TIMEOUT_MS = 120_000

async function guard<T>(op: WalletOperation, ms: number, run: () => Promise<T>): Promise<T> {
  try {
    return await withWalletTimeout(run(), ms, op)
  } catch (error) {
    throw normalizeWalletError(error, op)
  }
}

export const seekerConnectPort: WalletProviderPort = {
  source: 'seeker-connect',
  restore: () =>
    guard('restore', 10_000, async () => (await seekerRestore())?.accounts[0]?.address ?? null).catch(() => null),
  connect: () =>
    guard('connect', CONNECT_TIMEOUT_MS, async () => {
      const auth = await seekerConnect()
      const address = auth.accounts[0]?.address
      if (!address) throw new Error('Wallet authorized no accounts')
      return address
    }),
  disconnect: () => guard('disconnect', 10_000, seekerDisconnect),
  signTransaction: (tx) => guard('sign', SIGN_TIMEOUT_MS, () => seekerSignTransaction(tx)),
  signAndSendTransaction: (tx, minContextSlot) =>
    guard('sign', SIGN_TIMEOUT_MS, async () =>
      signatureToBase58(await seekerSignAndSendTransaction(tx, minContextSlot)),
    ),
  signMessage: (address, message) =>
    guard('sign', SIGN_TIMEOUT_MS, async () =>
      extractMessageSignature(message, await seekerSignMessage(address, message)),
    ),
}

type MobileWallet = ReturnType<typeof useMobileWallet>

/** MWA via @wallet-ui, which persists its authorization in AsyncStorage. */
export function createMwaPort(mwa: MobileWallet): WalletProviderPort {
  return {
    source: 'mobile-wallet-adapter',
    restore: async () => (mwa.account ? String(mwa.account.address) : null),
    connect: () => guard('connect', CONNECT_TIMEOUT_MS, async () => String((await mwa.connect()).address)),
    disconnect: () => guard('disconnect', 15_000, () => mwa.disconnect()),
    signTransaction: (tx) =>
      guard('sign', SIGN_TIMEOUT_MS, async () => {
        const signed = await mwa.signTransactions(getTransactionDecoder().decode(tx))
        return new Uint8Array(getTransactionEncoder().encode(signed))
      }),
    signAndSendTransaction: (tx, minContextSlot) =>
      guard('sign', SIGN_TIMEOUT_MS, async () =>
        signatureToBase58(
          await mwa.signAndSendTransactions(getTransactionDecoder().decode(tx), BigInt(minContextSlot)),
        ),
      ),
    signMessage: (_address, message) =>
      guard('sign', SIGN_TIMEOUT_MS, async () =>
        extractMessageSignature(message, new Uint8Array(await mwa.signMessages(message))),
      ),
  }
}

/** A 64-byte ed25519 transaction signature as the base58 string explorers use. */
export function signatureToBase58(signature: Uint8Array): string {
  if (signature.length !== 64) {
    throw new Error(`Wallet returned a ${signature.length}-byte signature, expected 64`)
  }
  return getBase58Decoder().decode(signature)
}

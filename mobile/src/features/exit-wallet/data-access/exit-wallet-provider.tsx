import { getTransactionDecoder, getTransactionEncoder } from '@solana/kit'
import { useMobileWallet } from '@wallet-ui/react-native-kit'
import { createContext, type PropsWithChildren, useCallback, useContext, useEffect, useMemo, useState } from 'react'

import { useAppCluster } from '@/features/cluster/data-access/cluster-provider'
import {
  configureSeekerConnect,
  type SeekerAvailability,
  seekerConnect,
  seekerDisconnect,
  seekerRestore,
  seekerSignTransaction,
  shouldFallBackToMwa,
} from '@/features/exit-wallet/data-access/seeker-connect'
import { env } from '@/lib/config/env'

export type WalletSource = 'seeker-connect' | 'mobile-wallet-adapter'

export interface ExitWallet {
  /** Base58 address of the connected account, or null. */
  address: string | null
  source: WalletSource | null
  seekerAvailability: SeekerAvailability | 'checking'
  isConnecting: boolean
  connect(): Promise<string>
  disconnect(): Promise<void>
  /**
   * Ask the user's wallet to sign serialized transaction bytes ON-DEVICE.
   * Keys never leave the wallet; callers must verify the transaction first
   * (see verifyUnsignedExitTransaction).
   */
  signTransaction(transaction: Uint8Array): Promise<Uint8Array>
}

const ExitWalletContext = createContext<ExitWallet | undefined>(undefined)

/**
 * Unifies Seeker Connect (preferred on Seeker / Android devices where it can
 * reach a wallet) with Mobile Wallet Adapter (fallback, via the template's
 * @wallet-ui provider). Must be rendered inside MobileWalletProvider.
 */
export function ExitWalletProvider({ children }: PropsWithChildren) {
  const mwa = useMobileWallet()
  const { cluster } = useAppCluster()
  const [seekerAvailability, setSeekerAvailability] = useState<ExitWallet['seekerAvailability']>('checking')
  const [seekerAddress, setSeekerAddress] = useState<string | null>(null)
  const [isConnecting, setIsConnecting] = useState(false)

  useEffect(() => {
    let cancelled = false
    void (async () => {
      const availability = await configureSeekerConnect({
        identity: { name: env.appName, uri: env.appIdentityUri },
        chain: cluster.id,
      })
      if (cancelled) return
      setSeekerAvailability(availability)
      if (availability !== 'unsupported') {
        const restored = await seekerRestore().catch(() => null)
        if (!cancelled) setSeekerAddress(restored?.accounts[0]?.address ?? null)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [cluster.id])

  const mwaAddress = mwa.account ? String(mwa.account.address) : null
  const address = seekerAddress ?? mwaAddress
  const source: WalletSource | null = seekerAddress ? 'seeker-connect' : mwaAddress ? 'mobile-wallet-adapter' : null
  const seekerUsable = seekerAvailability === 'certified' || seekerAvailability === 'other'

  const connect = useCallback(async () => {
    setIsConnecting(true)
    try {
      if (seekerUsable) {
        try {
          const auth = await seekerConnect()
          const first = auth.accounts[0]?.address
          if (!first) throw new Error('Wallet authorized no accounts')
          setSeekerAddress(first)
          return first
        } catch (error) {
          if (!shouldFallBackToMwa(error)) throw error
        }
      }
      const account = await mwa.connect()
      return String(account.address)
    } finally {
      setIsConnecting(false)
    }
  }, [mwa, seekerUsable])

  const disconnect = useCallback(async () => {
    if (seekerAddress) {
      await seekerDisconnect()
      setSeekerAddress(null)
    }
    if (mwa.account) {
      await mwa.disconnect()
    }
  }, [mwa, seekerAddress])

  const signTransaction = useCallback(
    async (transaction: Uint8Array) => {
      if (source === 'seeker-connect') {
        return seekerSignTransaction(transaction)
      }
      if (source === 'mobile-wallet-adapter') {
        const signed = await mwa.signTransactions(getTransactionDecoder().decode(transaction))
        return new Uint8Array(getTransactionEncoder().encode(signed))
      }
      throw new Error('Connect a wallet first')
    },
    [mwa, source],
  )

  const value = useMemo<ExitWallet>(
    () => ({ address, source, seekerAvailability, isConnecting, connect, disconnect, signTransaction }),
    [address, source, seekerAvailability, isConnecting, connect, disconnect, signTransaction],
  )

  return <ExitWalletContext.Provider value={value}>{children}</ExitWalletContext.Provider>
}

export function useExitWallet(): ExitWallet {
  const ctx = useContext(ExitWalletContext)
  if (!ctx) {
    throw new Error('useExitWallet must be used within ExitWalletProvider')
  }
  return ctx
}

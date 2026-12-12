import { useMobileWallet } from '@wallet-ui/react-native-kit'
import {
  createContext,
  type PropsWithChildren,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { createMMKV } from 'react-native-mmkv'

import { useAppCluster } from '@/features/cluster/data-access/cluster-provider'
import { configureSeekerConnect, type SeekerAvailability } from '@/features/exit-wallet/data-access/seeker-connect'
import {
  createMwaPort,
  seekerConnectPort,
  type WalletProviderPort,
  type WalletSource,
} from '@/features/exit-wallet/data-access/wallet-ports'
import { WalletError, walletErrorMessage } from '@/features/exit-wallet/util/wallet-errors'
import { env } from '@/lib/config/env'

export type { WalletSource } from '@/features/exit-wallet/data-access/wallet-ports'

export type WalletStatus = 'restoring' | 'disconnected' | 'connecting' | 'connected'

export interface ExitWallet {
  status: WalletStatus
  /** Base58 address of the connected account, or null. */
  address: string | null
  source: WalletSource | null
  seekerAvailability: SeekerAvailability | 'checking'
  /** Last connect/disconnect error, normalized. Cleared on the next attempt. */
  error: WalletError | null
  /** Seeker Connect first (MWA fallback when it cannot reach a wallet), or the given source only. */
  connect(source?: WalletSource): Promise<string>
  disconnect(): Promise<void>
  /**
   * Ask the wallet to sign serialized transaction bytes ON-DEVICE. Only call
   * after verifyUnsignedExitTransaction and an explicit user confirmation.
   */
  signTransaction(transaction: Uint8Array): Promise<Uint8Array>
  /**
   * Ask the wallet to sign AND send (signAndSendTransactions); resolves to the
   * base58 signature. Only call after verifyUnsignedExitTransaction and an
   * explicit user confirmation.
   */
  signAndSendTransaction(transaction: Uint8Array, minContextSlot: number): Promise<string>
  /** Sign an off-chain message (Sign-In With Solana). Validate the message first. */
  signMessage(message: Uint8Array): Promise<Uint8Array>
}

const storage = createMMKV({ id: 'exit-wallet' })
const LAST_SOURCE_KEY = 'lastSource'

function readLastSource(): WalletSource | null {
  const v = storage.getString(LAST_SOURCE_KEY)
  return v === 'seeker-connect' || v === 'mobile-wallet-adapter' ? v : null
}

const ExitWalletContext = createContext<ExitWallet | undefined>(undefined)

/**
 * Seeker Connect first (when its native module reports a reachable wallet),
 * Mobile Wallet Adapter as fallback. Both are adapted to WalletProviderPort,
 * so the rest of the app sees one interface. Must be inside MobileWalletProvider.
 */
export function ExitWalletProvider({ children }: PropsWithChildren) {
  const mwa = useMobileWallet()
  const mwaPort = useMemo(() => createMwaPort(mwa), [mwa])
  const { cluster } = useAppCluster()

  const [seekerAvailability, setSeekerAvailability] = useState<ExitWallet['seekerAvailability']>('checking')
  const [status, setStatus] = useState<WalletStatus>('restoring')
  const [explicitSession, setSession] = useState<{ address: string; source: WalletSource } | null>(null)
  const [error, setError] = useState<WalletError | null>(null)
  const restoredFor = useRef<string | null>(null)

  const seekerUsable = seekerAvailability === 'certified' || seekerAvailability === 'other'
  const ports = useMemo<Record<WalletSource, WalletProviderPort>>(
    () => ({ 'seeker-connect': seekerConnectPort, 'mobile-wallet-adapter': mwaPort }),
    [mwaPort],
  )

  // Configure Seeker Connect for the active cluster, then restore the last session.
  useEffect(() => {
    let cancelled = false
    void (async () => {
      const availability = await configureSeekerConnect({
        identity: { name: env.appName, uri: env.appIdentityUri },
        chain: cluster.id,
        associationTimeoutMs: 30_000,
      })
      if (cancelled) return
      setSeekerAvailability(availability)

      if (restoredFor.current === cluster.id) return
      restoredFor.current = cluster.id
      const preferred = readLastSource()
      const order: WalletSource[] =
        preferred === 'mobile-wallet-adapter'
          ? ['mobile-wallet-adapter', 'seeker-connect']
          : ['seeker-connect', 'mobile-wallet-adapter']
      for (const source of order) {
        if (source === 'seeker-connect' && availability === 'unsupported') continue
        const address = await ports[source].restore().catch(() => null)
        if (cancelled) return
        if (address) {
          setSession({ address, source })
          setStatus('connected')
          return
        }
      }
      setStatus('disconnected')
    })()
    return () => {
      cancelled = true
    }
  }, [cluster.id, ports])

  // MWA restores its own cached account (AsyncStorage) asynchronously, possibly
  // after our restore pass. Derive it instead of copying it into state.
  const mwaRestored =
    !explicitSession && status !== 'connecting' && mwa.account && readLastSource() === 'mobile-wallet-adapter'
      ? { address: String(mwa.account.address), source: 'mobile-wallet-adapter' as const }
      : null
  const session = explicitSession ?? mwaRestored
  const effectiveStatus: WalletStatus = session ? 'connected' : status === 'connected' ? 'disconnected' : status

  const connect = useCallback(
    async (only?: WalletSource) => {
      setError(null)
      setStatus('connecting')
      const attempt = async (source: WalletSource) => {
        const address = await ports[source].connect()
        storage.set(LAST_SOURCE_KEY, source)
        setSession({ address, source })
        setStatus('connected')
        return address
      }
      try {
        if (only) {
          return await attempt(only)
        }
        if (seekerUsable) {
          try {
            return await attempt('seeker-connect')
          } catch (e) {
            // Fall back to MWA only when Seeker Connect cannot reach a wallet;
            // a user rejection must not silently open a second wallet prompt.
            if (!(e instanceof WalletError) || e.code !== 'unavailable') throw e
          }
        }
        return await attempt('mobile-wallet-adapter')
      } catch (e) {
        const err = e instanceof WalletError ? e : new WalletError('unknown', 'connect', String(e))
        setError(err)
        setStatus('disconnected')
        throw err
      }
    },
    [ports, seekerUsable],
  )

  const disconnect = useCallback(async () => {
    setError(null)
    const current = session
    setSession(null)
    setStatus('disconnected')
    storage.remove(LAST_SOURCE_KEY)
    if (current) {
      await ports[current.source].disconnect().catch((e: unknown) => {
        // Local state is already cleared; a failed remote deauthorize is not fatal.
        console.warn('[wallet] disconnect', e)
      })
    }
  }, [ports, session])

  const signTransaction = useCallback(
    async (transaction: Uint8Array) => {
      if (!session) {
        throw new WalletError('not_connected', 'sign', walletErrorMessage('not_connected', 'sign'))
      }
      try {
        return await ports[session.source].signTransaction(transaction)
      } catch (e) {
        if (e instanceof WalletError && e.code === 'session_lost') {
          setSession(null)
          setStatus('disconnected')
        }
        throw e
      }
    },
    [ports, session],
  )

  const signAndSendTransaction = useCallback(
    async (transaction: Uint8Array, minContextSlot: number) => {
      if (!session) {
        throw new WalletError('not_connected', 'sign', walletErrorMessage('not_connected', 'sign'))
      }
      try {
        return await ports[session.source].signAndSendTransaction(transaction, minContextSlot)
      } catch (e) {
        if (e instanceof WalletError && e.code === 'session_lost') {
          setSession(null)
          setStatus('disconnected')
        }
        throw e
      }
    },
    [ports, session],
  )

  const signMessage = useCallback(
    async (message: Uint8Array) => {
      if (!session) {
        throw new WalletError('not_connected', 'sign', walletErrorMessage('not_connected', 'sign'))
      }
      return ports[session.source].signMessage(session.address, message)
    },
    [ports, session],
  )

  const value = useMemo<ExitWallet>(
    () => ({
      status: effectiveStatus,
      address: session?.address ?? null,
      source: session?.source ?? null,
      seekerAvailability,
      error,
      connect,
      disconnect,
      signTransaction,
      signAndSendTransaction,
      signMessage,
    }),
    [
      effectiveStatus,
      session,
      seekerAvailability,
      error,
      connect,
      disconnect,
      signTransaction,
      signAndSendTransaction,
      signMessage,
    ],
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

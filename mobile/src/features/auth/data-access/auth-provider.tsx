import { getBase58Decoder } from '@solana/kit'
import { useQueryClient } from '@tanstack/react-query'
import { createContext, type PropsWithChildren, useCallback, useContext, useEffect, useMemo, useState } from 'react'

import { validateSignInMessage } from '@/features/auth/util/siws'
import { useExitWallet } from '@/features/exit-wallet/data-access/exit-wallet-provider'
import { exitApi } from '@/lib/api/exit-api'
import { clearSession, currentSession, loadSession, onSessionChange, saveSession } from '@/lib/auth/session-store'
import { authEnv } from '@/lib/config/env'

export type AuthStatus = 'loading' | 'signed_out' | 'signing_in' | 'signed_in'

export interface ExitAuth {
  status: AuthStatus
  /** Wallet of the backend session (always equals the connected wallet when signed in). */
  wallet: string | null
  error: string | null
  /** Sign-In With Solana: the wallet shows the message and the user approves it. */
  signIn(): Promise<void>
  signOut(opts?: { pushToken?: string }): Promise<void>
}

const AuthContext = createContext<ExitAuth | undefined>(undefined)

export function ExitAuthProvider({ children }: PropsWithChildren) {
  const wallet = useExitWallet()
  const queryClient = useQueryClient()
  const [sessionWallet, setSessionWallet] = useState<string | null>(currentSession()?.wallet ?? null)
  const [restored, setRestored] = useState(false)
  const [signingIn, setSigningIn] = useState(false)
  const [error, setError] = useState<string | null>(null)
  // Derived, never stored: avoids status drifting from the session.
  const status: AuthStatus = !restored
    ? 'loading'
    : signingIn
      ? 'signing_in'
      : sessionWallet
        ? 'signed_in'
        : 'signed_out'

  // Restore the stored session, then confirm it with the backend.
  useEffect(() => {
    const unsubscribe = onSessionChange((s) => setSessionWallet(s?.wallet ?? null))
    void (async () => {
      const s = await loadSession()
      if (s) {
        try {
          const info = await exitApi.authSession()
          if (info.wallet !== s.wallet) await clearSession()
        } catch {
          // 401 clears the session inside the HTTP client; network errors keep it for retry.
        }
      }
      setRestored(true)
    })()
    return unsubscribe
  }, [])

  // A session is only valid for the wallet that is connected right now.
  useEffect(() => {
    if (status === 'loading' || wallet.status === 'restoring' || wallet.status === 'connecting') return
    if (sessionWallet && sessionWallet !== wallet.address) {
      void clearSession()
    }
  }, [sessionWallet, status, wallet.address, wallet.status])

  const signIn = useCallback(async () => {
    if (!wallet.address) {
      setError('Connect a wallet first')
      return
    }
    setError(null)
    setSigningIn(true)
    try {
      const challenge = await exitApi.authChallenge(wallet.address)
      // Refuse to sign anything that is not a login to OUR domain for THIS wallet.
      validateSignInMessage(challenge.message, { address: wallet.address, domain: authEnv.domain, uri: authEnv.uri })
      const signature = await wallet.signMessage(new TextEncoder().encode(challenge.message))
      const session = await exitApi.authVerify({
        wallet: wallet.address,
        nonce: challenge.nonce,
        signature: getBase58Decoder().decode(signature),
      })
      await saveSession(session)
      await queryClient.invalidateQueries({ queryKey: ['exit'] })
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Sign-in failed')
    } finally {
      setSigningIn(false)
    }
  }, [queryClient, wallet])

  const signOut = useCallback(
    async (opts?: { pushToken?: string }) => {
      if (currentSession()) {
        if (opts?.pushToken) {
          await exitApi.unregisterDevice({ pushToken: opts.pushToken }).catch(() => undefined)
        }
        await exitApi.authLogout().catch(() => undefined)
      }
      await clearSession()
      queryClient.removeQueries({ queryKey: ['exit'], predicate: (q) => q.queryKey[1] !== 'health' })
    },
    [queryClient],
  )

  const value = useMemo<ExitAuth>(
    () => ({ status, wallet: sessionWallet, error, signIn, signOut }),
    [status, sessionWallet, error, signIn, signOut],
  )
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>
}

export function useExitAuth(): ExitAuth {
  const ctx = useContext(AuthContext)
  if (!ctx) throw new Error('useExitAuth must be used within ExitAuthProvider')
  return ctx
}

/** The wallet that may call wallet-scoped APIs: signed-in wallet, or the connected one when the backend has auth off. */
export function useApiWallet(authRequired: boolean | undefined): string | null {
  const { address } = useExitWallet()
  const auth = useExitAuth()
  if (!address) return null
  if (authRequired === false) return address
  return auth.status === 'signed_in' && auth.wallet === address ? address : null
}

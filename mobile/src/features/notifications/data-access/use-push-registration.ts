import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { getPushToken, type PushTokenResult } from '@/features/notifications/data-access/push-notifications'
import { exitApi } from '@/lib/api/exit-api'

export type PushRegistrationResult =
  Exclude<PushTokenResult, { status: 'granted' }> | { status: 'registered'; token: string }

let lastRegisteredToken: string | null = null

/** The push token most recently registered for the signed-in wallet (unregistered on sign-out). */
export function registeredPushToken(): string | null {
  return lastRegisteredToken
}

export function rememberRegisteredPushToken(token: string) {
  lastRegisteredToken = token
}

/** Ask for permission (if prompt), obtain the token and register it for the session wallet. */
export async function registerPushToken(wallet: string, prompt: boolean): Promise<PushRegistrationResult> {
  const result = await getPushToken({ prompt })
  if (result.status !== 'granted') {
    return result
  }
  await exitApi.registerDevice({ pubkey: wallet, fcmToken: result.token, platform: result.platform })
  lastRegisteredToken = result.token
  return { status: 'registered', token: result.token }
}

/** Where the latest registration outcome for a wallet is kept (automatic on connect, or the button). */
export const pushStatusKey = (wallet: string | null) => ['exit', 'push', wallet ?? ''] as const

/** The latest registration outcome for the wallet (undefined until one ran). */
export function usePushStatus(wallet: string | null) {
  return useQuery<PushRegistrationResult | null>({
    queryKey: pushStatusKey(wallet),
    queryFn: () => null,
    enabled: false,
    staleTime: Infinity,
  })
}

/** User-initiated "Enable alerts" action (retry after a denial or an error). */
export function usePushRegistration(wallet: string | null) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (): Promise<PushRegistrationResult> => {
      if (!wallet) {
        throw new Error('Connect a wallet before enabling alerts')
      }
      return registerPushToken(wallet, true)
    },
    onSuccess: (result) => queryClient.setQueryData(pushStatusKey(wallet), result),
  })
}

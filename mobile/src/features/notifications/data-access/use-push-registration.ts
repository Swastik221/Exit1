import { useMutation } from '@tanstack/react-query'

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
  await exitApi.registerDevice({ wallet, pushToken: result.token, platform: result.platform })
  lastRegisteredToken = result.token
  return { status: 'registered', token: result.token }
}

/** User-initiated "Enable alerts" action. */
export function usePushRegistration(wallet: string | null) {
  return useMutation({
    mutationFn: async (): Promise<PushRegistrationResult> => {
      if (!wallet) {
        throw new Error('Connect a wallet before enabling alerts')
      }
      return registerPushToken(wallet, true)
    },
  })
}

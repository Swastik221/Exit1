import { useMutation } from '@tanstack/react-query'

import { getPushToken, type PushTokenResult } from '@/features/notifications/data-access/push-notifications'
import { exitApi } from '@/lib/api/exit-api'

export type PushRegistrationResult =
  Exclude<PushTokenResult, { status: 'granted' }> | { status: 'registered'; token: string }

/** Ask for permission (user-initiated), obtain the token and register it with the backend. */
export async function registerPushToken(wallet: string, prompt: boolean): Promise<PushRegistrationResult> {
  const result = await getPushToken({ prompt })
  if (result.status !== 'granted') {
    return result
  }
  await exitApi.registerDevice({ wallet, pushToken: result.token, platform: result.platform })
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

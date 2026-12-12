import { useQueryClient } from '@tanstack/react-query'
import * as Notifications from 'expo-notifications'
import { useRootNavigationState, useRouter } from 'expo-router'
import { useEffect, useRef, useState } from 'react'

import { useApiWallet } from '@/features/auth/data-access/auth-provider'
import { useBackendHealth } from '@/features/exit/data-access/exit-queries'
import { apiPlatform } from '@/features/notifications/data-access/push-notifications'
import {
  pushStatusKey,
  registerPushToken,
  rememberRegisteredPushToken,
} from '@/features/notifications/data-access/use-push-registration'
import { createResponseDeduper, routeForNotificationData } from '@/features/notifications/util/notification-routing'
import { exitApi } from '@/lib/api/exit-api'

/**
 * Headless component that owns notification side effects:
 *  - cold start: app launched by tapping a notification while killed,
 *  - background/foreground taps,
 *  - foreground receipt (refresh alert data),
 *  - silent re-registration when the wallet changes or FCM rotates the token.
 */
export function NotificationsController() {
  const router = useRouter()
  const navigationReady = !!useRootNavigationState()?.key
  const queryClient = useQueryClient()
  const health = useBackendHealth()
  // Device tokens are tied to the AUTHENTICATED wallet (backend derives it from the session).
  const address = useApiWallet(health.data?.auth)
  const [shouldHandle] = useState(createResponseDeduper)

  // Taps (background + foreground) and cold start.
  useEffect(() => {
    if (!navigationReady) return

    const handle = (response: Notifications.NotificationResponse | null) => {
      if (!response || response.actionIdentifier !== Notifications.DEFAULT_ACTION_IDENTIFIER) return
      if (!shouldHandle(response.notification.request.identifier)) return
      const route = routeForNotificationData(response.notification.request.content.data)
      if (route) {
        router.push(route)
      }
    }

    // Killed-app cold start: the launching response is only available here.
    void Notifications.getLastNotificationResponseAsync().then((response) => {
      handle(response)
      void Notifications.clearLastNotificationResponseAsync()
    })

    const sub = Notifications.addNotificationResponseReceivedListener(handle)
    return () => sub.remove()
  }, [navigationReady, router, shouldHandle])

  // Foreground receipt: the handler shows the banner; refresh data behind it.
  useEffect(() => {
    const sub = Notifications.addNotificationReceivedListener((notification) => {
      const route = routeForNotificationData(notification.request.content.data)
      void queryClient.invalidateQueries({ queryKey: ['exit', 'alerts'] })
      if (route) {
        void queryClient.invalidateQueries({ queryKey: ['exit', 'token', route.params.mint] })
      }
    })
    return () => sub.remove()
  }, [queryClient])

  // On connect: ask for the notification permission (once per wallet per launch;
  // Android shows the dialog only until the user answers), get the FCM token and
  // POST /device. Re-register whenever FCM rotates the token.
  const prompted = useRef<string | null>(null)
  useEffect(() => {
    if (!address) return
    const prompt = prompted.current !== address
    prompted.current = address
    void registerPushToken(address, prompt)
      .then((result) => queryClient.setQueryData(pushStatusKey(address), result))
      .catch((e: unknown) => console.warn('[push] register', e))

    const sub = Notifications.addPushTokenListener((token) => {
      void exitApi
        .registerDevice({ pubkey: address, fcmToken: String(token.data), platform: apiPlatform })
        .then(() => rememberRegisteredPushToken(String(token.data)))
        .catch((e: unknown) => console.warn('[push] token refresh register', e))
    })
    return () => sub.remove()
  }, [address, queryClient])

  return null
}

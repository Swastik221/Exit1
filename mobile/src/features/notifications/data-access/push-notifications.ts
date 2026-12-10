import * as Device from 'expo-device'
import * as Notifications from 'expo-notifications'
import { AndroidImportance, SchedulableTriggerInputTypes } from 'expo-notifications'
import { Platform } from 'react-native'

import type { Platform as ApiPlatform } from '@/lib/api/types'

/** Must match backend/internal/push.ChannelID. */
export const ALERT_CHANNEL_ID = 'exit-risk-alerts'

/** Show alerts as banners even when the app is in the foreground. Call once at startup. */
export function configureNotificationHandling() {
  Notifications.setNotificationHandler({
    handleNotification: async () => ({
      shouldShowBanner: true,
      shouldShowList: true,
      shouldPlaySound: true,
      shouldSetBadge: false,
    }),
  })
}

export async function ensureAlertChannel() {
  if (Platform.OS === 'android') {
    // Android 13+: a channel must exist before the permission prompt appears.
    await Notifications.setNotificationChannelAsync(ALERT_CHANNEL_ID, {
      name: 'Risk alerts',
      description: 'Liquidity and sell-pressure alerts for tokens you watch',
      importance: AndroidImportance.MAX,
      vibrationPattern: [0, 250, 250, 250],
    })
  }
}

export type PushTokenResult =
  | { status: 'granted'; token: string; platform: ApiPlatform }
  | { status: 'denied' }
  | { status: 'unavailable'; reason: string }

export const apiPlatform: ApiPlatform = Platform.OS === 'ios' ? 'ios' : 'android'

/**
 * Returns the NATIVE device push token (an FCM registration token on
 * Android), which the Go backend uses with FCM HTTP v1 directly.
 * prompt=false never shows a permission dialog (used for silent re-registration).
 * Requires android.googleServicesFile in app config for a real FCM token.
 */
export async function getPushToken({ prompt }: { prompt: boolean }): Promise<PushTokenResult> {
  if (!Device.isDevice) {
    return {
      status: 'unavailable',
      reason: 'Push notifications need a physical device or a Google Play emulator image',
    }
  }
  await ensureAlertChannel()

  let { status } = await Notifications.getPermissionsAsync()
  if (status !== 'granted' && prompt) {
    status = (await Notifications.requestPermissionsAsync()).status
  }
  if (status !== 'granted') {
    return { status: 'denied' }
  }

  try {
    const { data } = await Notifications.getDevicePushTokenAsync()
    return { status: 'granted', token: String(data), platform: apiPlatform }
  } catch (error) {
    return {
      status: 'unavailable',
      reason:
        error instanceof Error
          ? `FCM token unavailable: ${error.message}`
          : 'Could not obtain a device push token (is Firebase configured?)',
    }
  }
}

/**
 * SIMULATED alert: schedules a LOCAL notification with the same data payload
 * the backend sends through FCM. It exercises foreground display, tap handling
 * and navigation on-device, but it does NOT prove FCM delivery.
 */
export async function scheduleSimulatedAlert(mint: string, alertId?: number) {
  await ensureAlertChannel()
  return Notifications.scheduleNotificationAsync({
    content: {
      title: 'Simulated alert (local)',
      body: 'Local test notification — not delivered through FCM.',
      data: { type: 'risk_alert', mint, alertId: alertId ? String(alertId) : '', level: 'high', simulated: 'true' },
    },
    trigger: { type: SchedulableTriggerInputTypes.TIME_INTERVAL, seconds: 2, channelId: ALERT_CHANNEL_ID },
  })
}

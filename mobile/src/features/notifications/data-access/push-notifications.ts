import * as Device from 'expo-device'
import * as Notifications from 'expo-notifications'
import { AndroidImportance } from 'expo-notifications'
import { Platform } from 'react-native'

import type { Platform as ApiPlatform } from '@/lib/api/types'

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

export type PushTokenResult =
  | { status: 'granted'; token: string; platform: ApiPlatform }
  | { status: 'denied' }
  | { status: 'unavailable'; reason: string }

/**
 * Requests permission and returns the NATIVE device push token (an FCM
 * registration token on Android), which the Go backend uses with Firebase
 * Cloud Messaging directly. Requires android.googleServicesFile in app config.
 */
export async function getPushToken(): Promise<PushTokenResult> {
  if (!Device.isDevice) {
    return {
      status: 'unavailable',
      reason: 'Push notifications need a physical device or a Google Play emulator image',
    }
  }

  if (Platform.OS === 'android') {
    // Android 13+: a channel must exist before the permission prompt appears.
    await Notifications.setNotificationChannelAsync(ALERT_CHANNEL_ID, {
      name: 'Risk alerts',
      importance: AndroidImportance.MAX,
      vibrationPattern: [0, 250, 250, 250],
    })
  }

  let { status } = await Notifications.getPermissionsAsync()
  if (status !== 'granted') {
    status = (await Notifications.requestPermissionsAsync()).status
  }
  if (status !== 'granted') {
    return { status: 'denied' }
  }

  try {
    const { data } = await Notifications.getDevicePushTokenAsync()
    return { status: 'granted', token: String(data), platform: Platform.OS === 'ios' ? 'ios' : 'android' }
  } catch (error) {
    return {
      status: 'unavailable',
      reason: error instanceof Error ? error.message : 'Could not obtain a device push token (is Firebase configured?)',
    }
  }
}

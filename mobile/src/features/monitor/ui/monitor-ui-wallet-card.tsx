import { Component, type ComponentType, type ReactNode, useEffect, useState } from 'react'
import { Text, View } from 'react-native'
import { useIsFocused } from 'expo-router'

import { useApiWallet, useExitAuth } from '@/features/auth/data-access/auth-provider'
import { useBackendHealth } from '@/features/exit/data-access/exit-queries'
import { useExitWallet } from '@/features/exit-wallet/data-access/exit-wallet-provider'
import { loadSeekerConnectButton } from '@/features/exit-wallet/data-access/seeker-connect'
import { Button, Label, Panel, type } from '@/features/exit-ui/brutal'
import { ice } from '@/features/ice'
import {
  registeredPushToken,
  usePushRegistration,
  usePushStatus,
} from '@/features/notifications/data-access/use-push-registration'
import { formatError } from '@/features/wallet/util/format-error'

/**
 * Short, plain reason for a push failure. The native Firebase error is long
 * and developer-facing; it means this build was made without Firebase config.
 */
const FIREBASE_MISSING = /googleServicesFile|FirebaseApp|Firebase Messaging|fcm-credentials/i

function pushReason(reason: string | null | undefined): string {
  if (!reason) return 'Alerts are not enabled on this device.'
  if (FIREBASE_MISSING.test(reason)) {
    return 'Push is not configured in this build (no Firebase app). Alerts still appear in the app.'
  }
  return reason.length > 160 ? `${reason.slice(0, 157)}...` : reason
}

const sourceLabel = { 'seeker-connect': 'Seeker Connect', 'mobile-wallet-adapter': 'Mobile Wallet Adapter' } as const

type SeekerButtonProps = {
  enabled?: boolean
  theme?: 'light' | 'dark'
  onPress?: () => void
  style?: object
}

/** If the native Seeker button cannot render, fall back to a plain one rather than crash. */
class Fallback extends Component<{ fallback: ReactNode; children: ReactNode }, { failed: boolean }> {
  state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  render() {
    return this.state.failed ? this.props.fallback : this.props.children
  }
}

/** Connect: Seeker Connect as the primary button, Mobile Wallet Adapter underneath for other devices. */
function ConnectCard() {
  const wallet = useExitWallet()
  // The native Seeker button is a Jetpack Compose view. Compose throws (and the
  // error boundary cannot catch it) if React Native measures it while its screen
  // is detached, e.g. Home rendering in the background after Disconnect on
  // Settings. Mount it only while this screen is focused.
  const focused = useIsFocused()
  const [SeekerButton, setSeekerButton] = useState<ComponentType<SeekerButtonProps> | null>(null)
  const connecting = wallet.status === 'connecting'
  const seekerUsable = wallet.seekerAvailability === 'certified' || wallet.seekerAvailability === 'other'

  useEffect(() => {
    if (!seekerUsable) return
    let cancelled = false
    void loadSeekerConnectButton().then((b) => {
      if (!cancelled && b) setSeekerButton(() => b as unknown as ComponentType<SeekerButtonProps>)
    })
    return () => {
      cancelled = true
    }
  }, [seekerUsable])

  const connectSeeker = () => void wallet.connect().catch(() => undefined)
  const connectMwa = () => void wallet.connect('mobile-wallet-adapter').catch(() => undefined)
  const plainSeeker = (
    <Button isDisabled={connecting} onPress={connectSeeker}>
      {connecting ? 'Waiting for wallet' : 'Connect with Seeker'}
    </Button>
  )

  return (
    <Panel title="Connect your wallet" tone="ink">
      <Text style={type.small}>EXIT never sees your keys. Exits are signed in your own wallet on this device.</Text>
      {wallet.error ? (
        <Text style={{ color: wallet.error.code === 'rejected' ? ice.muted : ice.alarm, fontSize: 13 }}>
          {wallet.error.message}
        </Text>
      ) : null}
      {wallet.seekerAvailability === 'checking' ? (
        <Text style={type.muted}>Looking for a wallet on this device.</Text>
      ) : seekerUsable ? (
        SeekerButton && focused ? (
          <Fallback fallback={plainSeeker}>
            <SeekerButton
              enabled={!connecting}
              onPress={connectSeeker}
              style={{ height: 56, width: '100%' }}
              theme="light"
            />
          </Fallback>
        ) : (
          plainSeeker
        )
      ) : null}
      <Button
        isDisabled={connecting || wallet.seekerAvailability === 'checking'}
        onPress={connectMwa}
        variant={seekerUsable ? 'outline' : 'primary'}
      >
        {connecting ? 'Waiting for wallet' : 'Use Mobile Wallet Adapter'}
      </Button>
      <Text style={type.note}>
        {seekerUsable
          ? 'Seeker Connect on Seeker devices; Mobile Wallet Adapter works with any Solana wallet app.'
          : 'Mobile Wallet Adapter works with any Solana wallet app installed on this phone.'}
      </Text>
    </Panel>
  )
}

export function MonitorUiWalletCard() {
  const wallet = useExitWallet()
  const auth = useExitAuth()
  const health = useBackendHealth()
  const authRequired = health.data?.auth !== false
  const apiWallet = useApiWallet(health.data?.auth)
  const push = usePushRegistration(apiWallet)
  const latest = usePushStatus(apiWallet).data

  const pushStatus = latest
    ? latest.status === 'registered'
      ? 'Alerts enabled on this device.'
      : latest.status === 'denied'
        ? 'Notification permission denied. Enable it in system settings to receive alerts.'
        : pushReason(latest.reason)
    : push.isError
      ? pushReason(formatError(push.error))
      : null
  const rawReason = latest?.status === 'unavailable' ? latest.reason : push.isError ? formatError(push.error) : ''
  // Without Firebase in the build, asking again cannot succeed: do not offer it.
  const pushUnavailable = FIREBASE_MISSING.test(rawReason ?? '')

  if (wallet.status === 'restoring') {
    return (
      <Panel title="Wallet">
        <Text style={type.muted}>Restoring wallet session.</Text>
      </Panel>
    )
  }

  if (!wallet.address) return <ConnectCard />

  return (
    <Panel aside={wallet.source ? sourceLabel[wallet.source] : undefined} title="Wallet">
      <Text selectable style={type.mono}>
        {wallet.address}
      </Text>
      {authRequired && !apiWallet ? (
        <View style={{ gap: 8 }}>
          <Text style={type.muted}>
            Sign in to prove you own this wallet. Your wallet shows a sign-in message to approve; it is not a
            transaction and costs nothing.
          </Text>
          {auth.error ? <Text style={{ color: ice.alarm, fontSize: 13 }}>{auth.error}</Text> : null}
          <Button
            isDisabled={auth.status === 'signing_in' || auth.status === 'loading'}
            onPress={() => void auth.signIn()}
          >
            {auth.status === 'signing_in' ? 'Waiting for wallet' : 'Sign in'}
          </Button>
        </View>
      ) : null}
      {pushStatus ? (
        <View style={{ gap: 4 }}>
          <View style={{ alignItems: 'center', flexDirection: 'row', gap: 8 }}>
            <View
              style={{
                backgroundColor: latest?.status === 'registered' ? ice.ink : ice.surface,
                borderColor: ice.ink,
                borderWidth: 2,
                height: 10,
                width: 10,
              }}
            />
            <Label color={latest?.status === 'registered' ? ice.ink : ice.muted}>
              {latest?.status === 'registered' ? 'Push on' : 'Push off'}
            </Label>
          </View>
          <Text style={type.muted}>{pushStatus}</Text>
        </View>
      ) : null}
      <View style={{ flexDirection: 'row', gap: 8 }}>
        {apiWallet && latest?.status !== 'registered' && !pushUnavailable ? (
          <Button flex isDisabled={push.isPending} onPress={() => push.mutate()} variant="primary">
            {push.isPending ? 'Enabling' : 'Enable push'}
          </Button>
        ) : null}
        <Button
          flex
          onPress={async () => {
            await auth.signOut({ pushToken: registeredPushToken() ?? undefined })
            await wallet.disconnect()
          }}
          variant="outline"
        >
          Disconnect
        </Button>
      </View>
    </Panel>
  )
}

import Constants from 'expo-constants'
import { useRouter } from 'expo-router'
import { Text, View } from 'react-native'

import { useApiWallet, useExitAuth } from '@/features/auth/data-access/auth-provider'
import {
  useBackendHealth,
  useDeleteWatch,
  useHoldingsResponse,
  useStartDemo,
} from '@/features/exit/data-access/exit-queries'
import { useExitWallet } from '@/features/exit-wallet/data-access/exit-wallet-provider'
import { Attribution } from '@/features/exit-ui/attribution'
import { Button, KV, Panel, Toggle, type } from '@/features/exit-ui/brutal'
import { DemoBanner } from '@/features/exit-ui/demo-banner'
import { ice } from '@/features/ice'
import { registeredPushToken } from '@/features/notifications/data-access/use-push-registration'
import { ShellUiPage } from '@/features/shell/ui/shell-ui-page'
import { formatError } from '@/features/wallet/util/format-error'
import packageJson from '../../../package.json'

const LIMITATIONS =
  'The liquidity index is exact for constant-product pools and approximate for concentrated-liquidity pools. Alerts are heuristics from on-chain data, not predictions. Android battery managers (Xiaomi, Oppo, Vivo) can delay notifications. The free CoinGecko tier limits how many tokens can be watched.'

export function SettingsFeatureEntry() {
  const router = useRouter()
  const wallet = useExitWallet()
  const auth = useExitAuth()
  const health = useBackendHealth()
  const address = useApiWallet(health.data?.auth)
  const holdings = useHoldingsResponse(address)
  const startDemo = useStartDemo(address ?? '')
  const stopDemo = useDeleteWatch(address ?? '')
  const demoHolding = holdings.data?.items.find((h) => h.demo)
  const demoOn = !!demoHolding
  const appVersion = `${Constants.expoConfig?.name ?? 'EXIT'} v${packageJson.version}`

  return (
    <ShellUiPage>
      <DemoBanner label={holdings.data?.demoLabel} />

      <Panel aside={demoOn ? 'On' : 'Off'} title="Demo mode" tone="ink">
        <View style={{ alignItems: 'center', flexDirection: 'row', gap: 14 }}>
          <Text style={[type.small, { flex: 1 }]}>
            Replay a real liquidity removal against a sample position, through the real engine and alert path.
          </Text>
          <Toggle
            accessibilityLabel="Demo mode"
            disabled={!address || !health.data?.demo || startDemo.isPending || stopDemo.isPending}
            onValueChange={(on) => {
              if (on) {
                startDemo.mutate(undefined, {
                  onSuccess: (res) => router.push({ pathname: '/token/[mint]', params: { mint: res.mint } }),
                })
              } else if (demoHolding?.watchId) {
                stopDemo.mutate(demoHolding.watchId)
              }
            }}
            value={demoOn || startDemo.isPending}
          />
        </View>
        {!address ? <Text style={type.note}>Connect a wallet to start the demo.</Text> : null}
        {health.data && !health.data.demo ? (
          <Text style={type.note}>Demo mode is disabled on this backend.</Text>
        ) : null}
        {startDemo.isError ? (
          <Text style={[type.small, { color: ice.alarm }]}>{formatError(startDemo.error)}</Text>
        ) : null}
      </Panel>

      <Panel title="Wallet">
        <Text selectable style={type.mono}>
          {wallet.address ?? 'Not connected'}
        </Text>
        {wallet.address ? (
          <Button
            onPress={async () => {
              await auth.signOut({ pushToken: registeredPushToken() ?? undefined })
              await wallet.disconnect()
            }}
            variant="outline"
          >
            Disconnect
          </Button>
        ) : null}
      </Panel>

      <Panel gap={0} title="About">
        <KV label="Version" value={appVersion} />
        <KV label="Custody" value="None, your wallet signs" />
        <KV label="Market data" last value="CoinGecko" />
        <Text style={[type.small, { paddingTop: 10 }]}>
          EXIT never holds a key. The backend builds unsigned transactions; your wallet signs and sends them from this
          device.
        </Text>
      </Panel>

      <Panel title="Known limitations">
        <Text style={type.muted}>{LIMITATIONS}</Text>
      </Panel>

      <Attribution />
    </ShellUiPage>
  )
}

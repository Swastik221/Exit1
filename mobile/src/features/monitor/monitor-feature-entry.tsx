import { Text, View } from 'react-native'

import { useApiWallet } from '@/features/auth/data-access/auth-provider'
import { useBackendHealth } from '@/features/exit/data-access/exit-queries'
import { Attribution } from '@/features/exit-ui/attribution'
import { b, Label, type } from '@/features/exit-ui/brutal'
import { ice } from '@/features/ice'
import { MonitorUiAlerts } from '@/features/monitor/ui/monitor-ui-alerts'
import { MonitorUiBackendStatus } from '@/features/monitor/ui/monitor-ui-backend-status'
import { MonitorUiCheckToken } from '@/features/monitor/ui/monitor-ui-check-token'
import { MonitorUiDemo } from '@/features/monitor/ui/monitor-ui-demo'
import { MonitorUiHome } from '@/features/monitor/ui/monitor-ui-home'
import { MonitorUiWalletCard } from '@/features/monitor/ui/monitor-ui-wallet-card'
import { ShellUiPage } from '@/features/shell/ui/shell-ui-page'

/** What a judge opening the app cold needs to know in three seconds. */
const HOW = [
  ['01', 'Watch', 'EXIT reads the pools behind every token you hold.'],
  ['02', 'Alert', 'A push the moment liquidity starts leaving.'],
  ['03', 'Exit', 'Sell into USDC from your own wallet, in one sheet.'],
] as const

const ONE_LINE =
  'EXIT watches the liquidity behind your tokens and alerts you when it starts leaving, before the price falls. Your tokens never leave your wallet.'

export function MonitorFeatureEntry() {
  const health = useBackendHealth()
  const address = useApiWallet(health.data?.auth)

  return (
    <ShellUiPage>
      <MonitorUiBackendStatus />
      {address ? (
        <>
          {/* The worst thickness headline leads; CoinGecko attribution closes the screen. */}
          <MonitorUiHome wallet={address} />
          <MonitorUiAlerts wallet={address} />
          <MonitorUiCheckToken />
          <MonitorUiDemo wallet={address} />
          <MonitorUiWalletCard />
          <Attribution />
        </>
      ) : (
        <>
          <View style={{ gap: 10 }}>
            <Label>Liquidity watch for Solana</Label>
            <Text style={type.title}>{ONE_LINE}</Text>
          </View>
          <View style={{ borderColor: ice.ink, borderWidth: b.rule }}>
            {HOW.map(([n, head, line], i) => (
              <View
                key={n}
                style={{
                  borderTopColor: ice.ink,
                  borderTopWidth: i === 0 ? 0 : b.rule,
                  flexDirection: 'row',
                }}
              >
                <View
                  style={{
                    alignItems: 'center',
                    backgroundColor: ice.ink,
                    justifyContent: 'center',
                    width: 52,
                  }}
                >
                  <Text style={[type.number, { color: '#FFFFFF', fontSize: 16 }]}>{n}</Text>
                </View>
                <View style={{ backgroundColor: ice.surface, flex: 1, gap: 2, padding: 12 }}>
                  <Label>{head}</Label>
                  <Text style={type.small}>{line}</Text>
                </View>
              </View>
            ))}
          </View>
          <MonitorUiWalletCard />
        </>
      )}
    </ShellUiPage>
  )
}

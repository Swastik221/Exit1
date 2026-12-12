import { useRouter } from 'expo-router'
import { Text, View } from 'react-native'

import { useBackendHealth, useStartDemo } from '@/features/exit/data-access/exit-queries'
import { Button, Panel, type } from '@/features/exit-ui/brutal'
import { ice } from '@/features/ice'
import { formatError } from '@/features/wallet/util/format-error'

const STEPS = [
  ['T+00s', 'A sample position appears on solid ice.'],
  ['T+20s', 'The pool is drained; the ice breaks.'],
  ['T+35s', 'The real trigger fires the alert.'],
] as const

/**
 * Demo mode: replays a real historical liquidity removal through the real
 * engine, trigger rule and push path against a synthetic position. Only the
 * pool data is injected; every screen carries the disclosure banner.
 */
export function MonitorUiDemo({ wallet }: { wallet: string }) {
  const router = useRouter()
  const health = useBackendHealth()
  const demo = useStartDemo(wallet)

  if (!health.data?.demo) return null
  const pushMode = health.data.push

  return (
    <Panel aside={pushMode === 'fcm' ? 'Push: FCM' : 'Push: simulated'} title="Demo mode">
      <Text style={type.small}>
        Replays a real liquidity removal, recorded on-chain, on a compressed clock. No real transaction will be signed.
      </Text>
      <View>
        {STEPS.map(([t, line], i) => (
          <View
            key={t}
            style={{
              borderTopColor: ice.iceEdge,
              borderTopWidth: i === 0 ? 0 : 1,
              flexDirection: 'row',
              gap: 12,
              paddingVertical: 6,
            }}
          >
            <Text style={[type.number, { fontSize: 12, width: 52 }]}>{t}</Text>
            <Text style={[type.small, { flex: 1 }]}>{line}</Text>
          </View>
        ))}
      </View>
      {demo.isError ? <Text style={[type.small, { color: ice.alarm }]}>{formatError(demo.error)}</Text> : null}
      <Button
        isDisabled={demo.isPending}
        onPress={() =>
          demo.mutate(undefined, {
            onSuccess: (res) => router.push({ pathname: '/token/[mint]', params: { mint: res.mint } }),
          })
        }
        variant="outline"
      >
        {demo.isPending ? 'Starting' : 'Start demo'}
      </Button>
    </Panel>
  )
}

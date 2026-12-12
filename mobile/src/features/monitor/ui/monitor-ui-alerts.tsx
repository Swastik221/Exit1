import { useRouter } from 'expo-router'
import { Pressable, Text, View } from 'react-native'

import { useAlerts } from '@/features/exit/data-access/exit-queries'
import { b, Panel, type } from '@/features/exit-ui/brutal'
import { ice } from '@/features/ice'
import { MonitorUiRiskChip } from '@/features/monitor/ui/monitor-ui-risk-chip'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import { formatError } from '@/features/wallet/util/format-error'

export function MonitorUiAlerts({ wallet }: { wallet: string }) {
  const router = useRouter()
  const alerts = useAlerts(wallet)
  if (alerts.isSuccess && alerts.data.length === 0) return null
  const shown = alerts.data?.slice(0, 10) ?? []

  return (
    <Panel
      aside={alerts.isSuccess ? String(alerts.data.length) : undefined}
      gap={0}
      padded={false}
      title="Recent alerts"
    >
      {alerts.isPending ? (
        <Text style={[type.muted, { padding: b.pad }]}>Loading.</Text>
      ) : alerts.isError ? (
        <Text style={[type.small, { color: ice.alarm, padding: b.pad }]}>{formatError(alerts.error)}</Text>
      ) : (
        <>
          {shown.map((alert, i) => (
            <Pressable
              accessibilityRole="button"
              key={alert.id}
              onPress={() =>
                router.push({ pathname: '/token/[mint]', params: { mint: alert.mint, alertId: String(alert.id) } })
              }
              style={({ pressed }) => ({
                backgroundColor: pressed ? ice.iceFill : ice.surface,
                borderTopColor: ice.ink,
                borderTopWidth: i === 0 ? 0 : 1,
                gap: 4,
                padding: b.pad,
              })}
            >
              <View style={{ alignItems: 'center', flexDirection: 'row', justifyContent: 'space-between' }}>
                <Text style={[type.mono, { color: ice.muted, fontSize: 11 }]}>
                  {new Date(alert.createdAt).toLocaleString()}
                </Text>
                <MonitorUiRiskChip level={alert.level} />
              </View>
              <Text style={[type.small, { fontWeight: '600' }]}>{alert.reason}</Text>
              <Text style={[type.mono, { color: ice.muted, fontSize: 11 }]}>{ellipsify(alert.mint, 6)}</Text>
            </Pressable>
          ))}
          <Text style={[type.note, { borderTopColor: ice.ink, borderTopWidth: b.rule, padding: b.pad }]}>
            Signals from on-chain pool data, not predictions or financial advice.
          </Text>
        </>
      )}
    </Panel>
  )
}

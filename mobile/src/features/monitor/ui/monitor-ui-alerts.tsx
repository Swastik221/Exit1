import { useRouter } from 'expo-router'
import { Card } from 'heroui-native/card'
import { Pressable, Text, View } from 'react-native'

import { useAlerts } from '@/features/exit/data-access/exit-queries'
import { MonitorUiRiskChip } from '@/features/monitor/ui/monitor-ui-risk-chip'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import { formatError } from '@/features/wallet/util/format-error'

export function MonitorUiAlerts({ wallet }: { wallet: string }) {
  const router = useRouter()
  const alerts = useAlerts(wallet)

  return (
    <Card className="gap-3 p-4">
      <Card.Title>Recent alerts</Card.Title>
      <Card.Description>Signals from on-chain data — not predictions or financial advice.</Card.Description>
      {alerts.isPending ? (
        <Card.Description>Loading…</Card.Description>
      ) : alerts.isError ? (
        <Text className="text-sm text-danger">{formatError(alerts.error)}</Text>
      ) : alerts.data.length === 0 ? (
        <Card.Description>No alerts for your watched tokens.</Card.Description>
      ) : (
        <View className="gap-3">
          {alerts.data.slice(0, 10).map((alert) => (
            <Pressable
              className="gap-1"
              key={alert.id}
              onPress={() =>
                router.push({ pathname: '/token/[mint]', params: { mint: alert.mint, alertId: String(alert.id) } })
              }
            >
              <View className="flex-row items-center justify-between">
                <Text className="font-mono text-neutral-900 dark:text-white">{ellipsify(alert.mint, 6)}</Text>
                <MonitorUiRiskChip level={alert.level} />
              </View>
              <Text className="text-sm text-neutral-600 dark:text-neutral-300">{alert.reason}</Text>
              <Text className="text-xs text-neutral-500">{new Date(alert.createdAt).toLocaleString()}</Text>
            </Pressable>
          ))}
        </View>
      )}
    </Card>
  )
}

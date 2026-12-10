import { useRouter } from 'expo-router'
import { Button } from 'heroui-native/button'
import { Card } from 'heroui-native/card'
import { Text } from 'react-native'

import { useBackendHealth, useStartDemo } from '@/features/exit/data-access/exit-queries'
import { scheduleSimulatedAlert } from '@/features/notifications/data-access/push-notifications'
import { formatError } from '@/features/wallet/util/format-error'

/** Demo + test controls. Everything here is clearly labelled as simulated. */
export function MonitorUiDemo({ wallet }: { wallet: string }) {
  const router = useRouter()
  const health = useBackendHealth()
  const demo = useStartDemo(wallet)

  if (!health.data?.demo) return null
  const pushMode = health.data.push

  return (
    <Card className="gap-3 p-4">
      <Card.Title>Demo mode</Card.Title>
      <Card.Description>
        Runs a scripted liquidity-pull on a synthetic DEMO token. Alerts are labelled [Demo] and are not real market
        data.
      </Card.Description>
      <Text className="text-xs text-neutral-500">
        Backend push mode: {pushMode === 'fcm' ? 'FCM (real delivery)' : 'SIMULATED — backend logs pushes only'}
      </Text>
      {demo.isError ? <Text className="text-sm text-danger">{formatError(demo.error)}</Text> : null}
      <Button
        isDisabled={demo.isPending}
        onPress={() =>
          demo.mutate(undefined, {
            onSuccess: (res) => router.push({ pathname: '/token/[mint]', params: { mint: res.mint } }),
          })
        }
      >
        {demo.isPending ? 'Starting…' : 'Start demo'}
      </Button>
      {demo.data ? (
        <Button onPress={() => void scheduleSimulatedAlert(demo.data.mint)} size="sm" variant="outline">
          Send local test notification (simulated, not FCM)
        </Button>
      ) : null}
    </Card>
  )
}

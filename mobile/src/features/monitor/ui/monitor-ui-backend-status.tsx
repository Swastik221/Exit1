import { Card } from 'heroui-native/card'
import { Chip } from 'heroui-native/chip'
import { View } from 'react-native'

import { useBackendHealth } from '@/features/exit/data-access/exit-queries'
import { formatError } from '@/features/wallet/util/format-error'
import { env } from '@/lib/config/env'

export function MonitorUiBackendStatus() {
  const health = useBackendHealth()
  const ok = health.data?.status === 'ok'

  return (
    <Card className="gap-2 p-4">
      <View className="flex-row items-center justify-between">
        <Card.Title>Monitoring service</Card.Title>
        <Chip color={health.isPending ? 'default' : ok ? 'success' : 'danger'} size="sm" variant="soft">
          {health.isPending ? 'Checking' : ok ? 'Online' : 'Offline'}
        </Chip>
      </View>
      <Card.Description>
        {health.isError
          ? formatError(health.error)
          : health.data
            ? `Backend ${health.data.version} · database ${health.data.database}`
            : env.exitApiUrl}
      </Card.Description>
    </Card>
  )
}

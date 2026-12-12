import { Text } from 'react-native'

import { useBackendHealth } from '@/features/exit/data-access/exit-queries'
import { Panel, type } from '@/features/exit-ui/brutal'
import { ice } from '@/features/ice'
import { formatError } from '@/features/wallet/util/format-error'
import { env } from '@/lib/config/env'

/** Silent while the backend is reachable; one block when it is not. */
export function MonitorUiBackendStatus() {
  const health = useBackendHealth()
  if (health.isPending || health.data?.status === 'ok') return null
  return (
    <Panel title="Monitoring service unreachable" tone="alarm">
      <Text style={type.small}>
        {health.isError ? formatError(health.error) : `Status: ${health.data?.status ?? 'unknown'}`}
      </Text>
      <Text style={[type.mono, { color: ice.muted, fontSize: 11 }]}>{env.exitApiUrl}</Text>
    </Panel>
  )
}

import { Button } from 'heroui-native/button'
import { Card } from 'heroui-native/card'
import { Chip } from 'heroui-native/chip'
import { Text, View } from 'react-native'

import { useExitWallet } from '@/features/exit-wallet/data-access/exit-wallet-provider'
import { usePushRegistration } from '@/features/notifications/data-access/use-push-registration'
import { formatError } from '@/features/wallet/util/format-error'

const sourceLabel = { 'seeker-connect': 'Seeker Connect', 'mobile-wallet-adapter': 'Mobile Wallet Adapter' } as const

export function MonitorUiWalletCard() {
  const wallet = useExitWallet()
  const push = usePushRegistration(wallet.address)

  const pushStatus = push.data
    ? push.data.status === 'registered'
      ? 'Alerts enabled on this device.'
      : push.data.status === 'denied'
        ? 'Notification permission denied — enable it in system settings.'
        : push.data.reason
    : push.isError
      ? formatError(push.error)
      : null

  if (wallet.status === 'restoring') {
    return (
      <Card className="p-4">
        <Card.Description>Restoring wallet session…</Card.Description>
      </Card>
    )
  }

  if (!wallet.address) {
    const connecting = wallet.status === 'connecting'
    return (
      <Card className="gap-3 p-4">
        <Card.Title>Connect your wallet</Card.Title>
        <Card.Description>
          EXIT never sees your keys. Exits are signed in your own wallet on this device.
        </Card.Description>
        {wallet.error && wallet.error.code !== 'rejected' ? (
          <Text className="text-sm text-danger">{wallet.error.message}</Text>
        ) : null}
        {wallet.error?.code === 'rejected' ? (
          <Text className="text-sm text-neutral-500">{wallet.error.message}</Text>
        ) : null}
        <Button
          isDisabled={connecting || wallet.seekerAvailability === 'checking'}
          onPress={() => void wallet.connect().catch(() => undefined)}
        >
          {connecting ? 'Waiting for wallet…' : wallet.error ? 'Try again' : 'Connect wallet'}
        </Button>
        <Text className="text-xs text-neutral-500">
          {wallet.seekerAvailability === 'certified' || wallet.seekerAvailability === 'other'
            ? 'Uses Seeker Connect.'
            : 'Uses Mobile Wallet Adapter.'}
        </Text>
      </Card>
    )
  }

  return (
    <Card className="gap-3 p-4">
      <View className="flex-row items-center justify-between">
        <Card.Title>Wallet</Card.Title>
        {wallet.source ? (
          <Chip size="sm" variant="soft">
            {sourceLabel[wallet.source]}
          </Chip>
        ) : null}
      </View>
      <Text className="font-mono text-xs text-neutral-900 dark:text-white" selectable>
        {wallet.address}
      </Text>
      {pushStatus ? <Card.Description>{pushStatus}</Card.Description> : null}
      <View className="flex-row gap-2">
        <Button className="flex-1" isDisabled={push.isPending} onPress={() => push.mutate()} variant="primary">
          {push.isPending ? 'Enabling…' : 'Enable alerts'}
        </Button>
        <Button className="flex-1" onPress={() => void wallet.disconnect()} variant="outline">
          Disconnect
        </Button>
      </View>
    </Card>
  )
}

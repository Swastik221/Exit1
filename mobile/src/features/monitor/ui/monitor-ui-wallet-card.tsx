import { Button } from 'heroui-native/button'
import { Card } from 'heroui-native/card'
import { Chip } from 'heroui-native/chip'
import { useState } from 'react'
import { View } from 'react-native'

import { useExitWallet } from '@/features/exit-wallet/data-access/exit-wallet-provider'
import { isUserCancellation } from '@/features/exit-wallet/data-access/seeker-connect'
import { usePushRegistration } from '@/features/notifications/data-access/use-push-registration'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import { formatError } from '@/features/wallet/util/format-error'

const sourceLabel = { 'seeker-connect': 'Seeker Connect', 'mobile-wallet-adapter': 'Mobile Wallet Adapter' } as const

export function MonitorUiWalletCard() {
  const wallet = useExitWallet()
  const push = usePushRegistration(wallet.address)
  const [error, setError] = useState<string | null>(null)

  const pushStatus = push.data
    ? push.data.status === 'registered'
      ? 'Alerts enabled on this device'
      : push.data.status === 'denied'
        ? 'Notification permission denied — enable it in system settings'
        : push.data.reason
    : push.isError
      ? formatError(push.error)
      : null

  if (!wallet.address) {
    return (
      <Card className="gap-3 p-4">
        <Card.Title>Connect your wallet</Card.Title>
        <Card.Description>
          EXIT never sees your keys. Exits are signed in your own wallet on this device.
        </Card.Description>
        {error ? <Card.Description className="text-danger">{error}</Card.Description> : null}
        <Button
          isDisabled={wallet.isConnecting || wallet.seekerAvailability === 'checking'}
          onPress={async () => {
            setError(null)
            try {
              await wallet.connect()
            } catch (e) {
              if (!isUserCancellation(e)) setError(formatError(e))
            }
          }}
        >
          {wallet.isConnecting ? 'Connecting…' : 'Connect wallet'}
        </Button>
      </Card>
    )
  }

  return (
    <Card className="gap-3 p-4">
      <View className="flex-row items-center justify-between">
        <Card.Title>{ellipsify(wallet.address, 6)}</Card.Title>
        {wallet.source ? (
          <Chip size="sm" variant="soft">
            {sourceLabel[wallet.source]}
          </Chip>
        ) : null}
      </View>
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

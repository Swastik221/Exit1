import { useRouter } from 'expo-router'
import { Card } from 'heroui-native/card'
import { Chip } from 'heroui-native/chip'
import { Pressable, Text, View } from 'react-native'

import { useHoldings } from '@/features/exit/data-access/exit-queries'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import { formatError } from '@/features/wallet/util/format-error'

export function MonitorUiHoldings({ wallet }: { wallet: string }) {
  const router = useRouter()
  const holdings = useHoldings(wallet)

  return (
    <Card className="gap-3 p-4">
      <Card.Title>Your tokens</Card.Title>
      {holdings.isPending ? (
        <Card.Description>Loading balances...</Card.Description>
      ) : holdings.isError ? (
        <Text className="text-sm text-danger">{formatError(holdings.error)}</Text>
      ) : holdings.data.length === 0 ? (
        <Card.Description>No SPL tokens in this wallet.</Card.Description>
      ) : (
        <View className="gap-2">
          {holdings.data.map((h) => (
            <Pressable
              className="flex-row items-center justify-between gap-2 py-1"
              key={h.mint}
              onPress={() => router.push({ pathname: '/token/[mint]', params: { mint: h.mint } })}
            >
              <Text className="flex-1 font-mono text-neutral-900 dark:text-white">
                {h.symbol || ellipsify(h.mint, 6)}
              </Text>
              <Text className="text-neutral-700 dark:text-neutral-200">{h.uiAmount}</Text>
              {h.watchId ? (
                <Chip size="sm" variant="soft">
                  Watching
                </Chip>
              ) : null}
            </Pressable>
          ))}
        </View>
      )}
    </Card>
  )
}

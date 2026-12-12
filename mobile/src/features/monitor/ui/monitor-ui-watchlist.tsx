import { isAddress } from '@solana/kit'
import { useRouter } from 'expo-router'
import { Button } from 'heroui-native/button'
import { Card } from 'heroui-native/card'
import { Input } from 'heroui-native/input'
import { useState } from 'react'
import { Pressable, Text, View } from 'react-native'

import { useCreateWatch, useDeleteWatch, useWatches } from '@/features/exit/data-access/exit-queries'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import { formatError } from '@/features/wallet/util/format-error'

export function MonitorUiWatchlist({ wallet }: { wallet: string }) {
  const router = useRouter()
  const watches = useWatches(wallet)
  const add = useCreateWatch(wallet)
  const remove = useDeleteWatch(wallet)
  const [mint, setMint] = useState('')
  const trimmed = mint.trim()
  const valid = isAddress(trimmed)

  return (
    <Card className="gap-3 p-4">
      <Card.Title>Watching</Card.Title>
      <Card.Description>Add a token mint to monitor its liquidity, holders and trade flow.</Card.Description>
      <Input
        autoCapitalize="none"
        autoCorrect={false}
        onChangeText={setMint}
        placeholder="Token mint address"
        value={mint}
      />
      {trimmed && !valid ? <Text className="text-sm text-danger">Not a valid Solana address</Text> : null}
      {add.isError ? <Text className="text-sm text-danger">{formatError(add.error)}</Text> : null}
      <Button
        isDisabled={!valid || add.isPending}
        onPress={() => add.mutate(trimmed, { onSuccess: () => setMint('') })}
        variant="outline"
      >
        {add.isPending ? 'Adding...' : 'Watch token'}
      </Button>

      {watches.isPending ? (
        <Card.Description>Loading...</Card.Description>
      ) : watches.isError ? (
        <Text className="text-sm text-danger">{formatError(watches.error)}</Text>
      ) : watches.data.length === 0 ? (
        <Card.Description>No tokens watched yet.</Card.Description>
      ) : (
        <View className="gap-2">
          {watches.data.map((w) => (
            <View className="flex-row items-center justify-between gap-2" key={w.id}>
              <Pressable
                className="flex-1"
                onPress={() => router.push({ pathname: '/token/[mint]', params: { mint: w.mint } })}
              >
                <Text className="font-mono text-neutral-900 dark:text-white">{w.symbol || ellipsify(w.mint, 6)}</Text>
              </Pressable>
              <Button isDisabled={remove.isPending} onPress={() => remove.mutate(w.id)} size="sm" variant="ghost">
                Remove
              </Button>
            </View>
          ))}
        </View>
      )}
    </Card>
  )
}

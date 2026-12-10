import { isAddress } from '@solana/kit'
import { Button } from 'heroui-native/button'
import { Card } from 'heroui-native/card'
import { Input } from 'heroui-native/input'
import { useState } from 'react'
import { Text, View } from 'react-native'

import { useAddToWatchlist, useRemoveFromWatchlist, useWatchlist } from '@/features/exit/data-access/exit-queries'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import { formatError } from '@/features/wallet/util/format-error'

export function MonitorUiWatchlist({ wallet }: { wallet: string }) {
  const watchlist = useWatchlist(wallet)
  const add = useAddToWatchlist(wallet)
  const remove = useRemoveFromWatchlist(wallet)
  const [mint, setMint] = useState('')
  const trimmed = mint.trim()
  const valid = isAddress(trimmed)

  return (
    <Card className="gap-3 p-4">
      <Card.Title>Watchlist</Card.Title>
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
        {add.isPending ? 'Adding…' : 'Watch token'}
      </Button>

      {watchlist.isPending ? (
        <Card.Description>Loading…</Card.Description>
      ) : watchlist.isError ? (
        <Text className="text-sm text-danger">{formatError(watchlist.error)}</Text>
      ) : watchlist.data.length === 0 ? (
        <Card.Description>No tokens watched yet.</Card.Description>
      ) : (
        <View className="gap-2">
          {watchlist.data.map((token) => (
            <View className="flex-row items-center justify-between gap-2" key={token.mint}>
              <Text className="flex-1 font-mono text-neutral-900 dark:text-white">
                {token.symbol || ellipsify(token.mint, 6)}
              </Text>
              <Button isDisabled={remove.isPending} onPress={() => remove.mutate(token.mint)} size="sm" variant="ghost">
                Remove
              </Button>
            </View>
          ))}
        </View>
      )}
    </Card>
  )
}

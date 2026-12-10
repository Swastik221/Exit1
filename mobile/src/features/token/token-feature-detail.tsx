import { isAddress } from '@solana/kit'
import { Button } from 'heroui-native/button'
import { Card } from 'heroui-native/card'
import { Chip } from 'heroui-native/chip'
import { Text, View } from 'react-native'

import { useApiWallet } from '@/features/auth/data-access/auth-provider'
import {
  useBackendHealth,
  useCreateWatch,
  useDeleteWatch,
  useHoldings,
  useTokenDetail,
} from '@/features/exit/data-access/exit-queries'
import { MonitorUiRiskChip } from '@/features/monitor/ui/monitor-ui-risk-chip'
import { SellPanel } from '@/features/sell/ui/sell-panel'
import { TokenUiIntelligence } from '@/features/token/ui/token-ui-intelligence'
import { ShellUiPage } from '@/features/shell/ui/shell-ui-page'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import { formatError } from '@/features/wallet/util/format-error'
import type { Market, MarketStatus } from '@/lib/api/types'

const usd = (n: number) =>
  n >= 1 ? `$${n.toLocaleString('en-US', { maximumFractionDigits: 0 })}` : `$${n.toPrecision(3)}`

const marketStatusText: Record<Exclude<MarketStatus, 'ok'>, string> = {
  not_configured: 'Market data unavailable: CoinGecko is not configured on the backend.',
  unavailable: 'Market data is temporarily unavailable.',
  no_pools: 'No liquidity pools found for this token.',
}

function MarketCard({ market }: { market: Market }) {
  return (
    <View className="gap-1">
      <Text className="text-2xl font-semibold text-neutral-900 dark:text-white">{usd(market.priceUsd)}</Text>
      <Text className={market.priceChange1hPct < 0 ? 'text-danger' : 'text-success'}>
        {market.priceChange1hPct.toFixed(1)}% 1h
      </Text>
      <Text className="text-sm text-neutral-600 dark:text-neutral-300">
        Liquidity {usd(market.liquidityUsd)} · 24h volume {usd(market.volume24hUsd)}
      </Text>
      <Text className="text-sm text-neutral-600 dark:text-neutral-300">
        Last hour: {market.buys1h} buys / {market.sells1h} sells · {market.poolCount} pool(s), top on{' '}
        {market.topPoolDex}
      </Text>
    </View>
  )
}

export function TokenFeatureDetail({ mint, highlightAlertId }: { mint: string; highlightAlertId?: number }) {
  const health = useBackendHealth()
  const address = useApiWallet(health.data?.auth)
  const valid = isAddress(mint)
  const detail = useTokenDetail(mint, address)
  const holdings = useHoldings(address)
  const createWatch = useCreateWatch(address ?? '')
  const deleteWatch = useDeleteWatch(address ?? '')

  if (!valid) {
    return (
      <ShellUiPage>
        <Card className="p-4">
          <Card.Title>Invalid token address</Card.Title>
        </Card>
      </ShellUiPage>
    )
  }

  const token = detail.data
  const symbol = token?.symbol || ellipsify(mint, 4)
  const holding = holdings.data?.find((h) => h.mint === mint)

  return (
    <ShellUiPage>
      <Card className="gap-2 p-4">
        <View className="flex-row items-center justify-between gap-2">
          <Card.Title className="text-2xl">{symbol}</Card.Title>
          {token?.demo ? (
            <Chip color="warning" size="sm" variant="soft">
              Demo token
            </Chip>
          ) : null}
        </View>
        {token?.name ? <Card.Description>{token.name}</Card.Description> : null}
        <Text className="font-mono text-xs text-neutral-500">{mint}</Text>
        {detail.isPending ? <Card.Description>Loading…</Card.Description> : null}
        {detail.isError ? <Text className="text-sm text-danger">{formatError(detail.error)}</Text> : null}
        {token?.market ? <MarketCard market={token.market} /> : null}
        {token && token.marketStatus !== 'ok' ? (
          <Card.Description>{marketStatusText[token.marketStatus]}</Card.Description>
        ) : null}
        {address && token ? (
          token.watch ? (
            <Button
              isDisabled={deleteWatch.isPending}
              onPress={() => deleteWatch.mutate(token.watch!.id)}
              size="sm"
              variant="outline"
            >
              Stop watching
            </Button>
          ) : (
            <Button isDisabled={createWatch.isPending} onPress={() => createWatch.mutate(mint)} size="sm">
              Watch this token
            </Button>
          )
        ) : null}
      </Card>

      {token?.intelligence ? <TokenUiIntelligence intel={token.intelligence} /> : null}

      {token?.risk ? (
        <Card className="gap-2 p-4">
          <View className="flex-row items-center justify-between">
            <Card.Title>Current risk</Card.Title>
            <MonitorUiRiskChip level={token.risk.level} />
          </View>
          <Card.Description>{token.risk.reason}</Card.Description>
          <Text className="text-xs text-neutral-500">
            Signals from on-chain data — not predictions or financial advice.
          </Text>
        </Card>
      ) : null}

      {address && holding ? <SellPanel holding={holding} symbol={symbol} /> : null}
      {address && !holding && holdings.isSuccess ? (
        <Card className="p-4">
          <Card.Description>You do not hold this token in the connected wallet.</Card.Description>
        </Card>
      ) : null}

      {token && token.alerts.length > 0 ? (
        <Card className="gap-3 p-4">
          <Card.Title>Alert history</Card.Title>
          {token.alerts.map((a) => (
            <View className={a.id === highlightAlertId ? 'gap-1 rounded-lg bg-warning/10 p-2' : 'gap-1 p-2'} key={a.id}>
              <View className="flex-row items-center justify-between">
                <Text className="text-xs text-neutral-500">{new Date(a.createdAt).toLocaleString()}</Text>
                <MonitorUiRiskChip level={a.level} />
              </View>
              <Text className="text-sm text-neutral-700 dark:text-neutral-200">{a.reason}</Text>
            </View>
          ))}
        </Card>
      ) : null}
    </ShellUiPage>
  )
}

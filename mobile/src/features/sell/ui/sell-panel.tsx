import { Button } from 'heroui-native/button'
import { Card } from 'heroui-native/card'
import { Chip } from 'heroui-native/chip'
import { useState } from 'react'
import { Linking, Text, View } from 'react-native'

import { useSellFlow, useSellStatus } from '@/features/sell/data-access/use-sell-flow'
import { formatUnits, portionOfAmount } from '@/features/sell/util/amounts'
import { explorerTxUrl } from '@/features/sell/util/explorer'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import type { Holding } from '@/lib/api/types'

const PORTIONS = [25, 50, 100] as const
const SOL_DECIMALS = 9

function Row({ label, value }: { label: string; value: string }) {
  return (
    <View className="flex-row justify-between gap-3">
      <Text className="text-sm text-neutral-500">{label}</Text>
      <Text className="flex-1 text-right text-sm text-neutral-900 dark:text-white">{value}</Text>
    </View>
  )
}

export function SellPanel({ holding, symbol }: { holding: Holding; symbol: string }) {
  const { state, getQuote, approve, reset } = useSellFlow(holding.mint)
  const [percent, setPercent] = useState<(typeof PORTIONS)[number]>(100)
  const sell = state.step === 'submitted' ? state.sell : null
  const status = useSellStatus(sell?.signature ?? null)
  const liveSell = status.data ?? sell
  const quote = 'quote' in state ? state.quote : undefined
  const needsAck = !!quote?.assessment?.requiresAcknowledgement
  // Acknowledgement belongs to ONE quote: a new quote starts unacknowledged.
  const [ackQuoteId, setAckQuoteId] = useState<string | null>(null)
  const acknowledged = !!quote && ackQuoteId === quote.quoteId
  const setAcknowledged = (toggle: (a: boolean) => boolean) =>
    setAckQuoteId(quote && toggle(acknowledged) ? quote.quoteId : null)

  return (
    <Card className="gap-3 p-4">
      <Card.Title>Exit position</Card.Title>
      <Card.Description>
        Balance: {holding.uiAmount} {symbol}. Sells route through Jupiter into SOL and are signed in your wallet.
      </Card.Description>

      {state.step === 'idle' || state.step === 'quoting' ? (
        <>
          <View className="flex-row gap-2">
            {PORTIONS.map((p) => (
              <Button
                className="flex-1"
                key={p}
                onPress={() => setPercent(p)}
                size="sm"
                variant={percent === p ? 'primary' : 'outline'}
              >
                {p === 100 ? 'All' : `${p}%`}
              </Button>
            ))}
          </View>
          <Button
            isDisabled={state.step === 'quoting'}
            onPress={() => void getQuote(portionOfAmount(holding.amount, percent))}
          >
            {state.step === 'quoting' ? 'Getting quote…' : 'Get quote'}
          </Button>
        </>
      ) : null}

      {quote && state.step !== 'submitted' ? (
        <View className="gap-2 rounded-xl border border-neutral-200 p-3 dark:border-neutral-800">
          <Row label="You sell" value={`${formatUnits(quote.inAmount, holding.decimals)} ${symbol}`} />
          <Row label="You receive (est.)" value={`${formatUnits(quote.outAmount, SOL_DECIMALS)} SOL`} />
          <Row label="Minimum received" value={`${formatUnits(quote.minOutAmount, SOL_DECIMALS)} SOL`} />
          <Row label="Price impact" value={`${(Number(quote.priceImpactPct) * 100).toFixed(2)}%`} />
          <Row label="Slippage limit" value={`${(quote.slippageBps / 100).toFixed(2)}%`} />
          <Row label="Route" value={quote.routeLabels.join(' → ') || 'Jupiter'} />
          {quote.assessment?.engineCostPct != null && quote.assessment.quotedCostPct != null ? (
            <Row
              label="Cost: Jupiter quote / EXIT pool model"
              value={`${quote.assessment.quotedCostPct.toFixed(2)}% / ${quote.assessment.engineCostPct.toFixed(2)}%`}
            />
          ) : null}
          <Text className="text-xs text-neutral-500">
            Quoted {new Date(quote.quotedAt).toLocaleTimeString()} · valid until{' '}
            {new Date(quote.expiresAt).toLocaleTimeString()}. {quote.disclaimer}
          </Text>
        </View>
      ) : null}

      {state.step === 'review' && quote?.assessment?.warnings.length ? (
        <View className="gap-1 rounded-xl bg-warning/10 p-3">
          {quote.assessment.warnings.map((w) => (
            <Text className="text-sm text-neutral-800 dark:text-neutral-100" key={w.code}>
              ⚠︎ {w.message}
            </Text>
          ))}
        </View>
      ) : null}

      {state.step === 'review' ? (
        <>
          {needsAck ? (
            <Button onPress={() => setAcknowledged((a) => !a)} variant={acknowledged ? 'primary' : 'outline'}>
              {acknowledged ? '✓ I understand these warnings' : 'I understand these warnings'}
            </Button>
          ) : null}
          <Text className="text-sm text-neutral-600 dark:text-neutral-300">
            Tapping approve opens your wallet. Review and approve the transaction there — EXIT cannot sign for you.
          </Text>
          <Button isDisabled={needsAck && !acknowledged} onPress={() => void approve(needsAck && acknowledged)}>
            Approve in wallet
          </Button>
          <Button
            onPress={() => {
              setAckQuoteId(null)
              reset()
            }}
            variant="ghost"
          >
            Cancel
          </Button>
        </>
      ) : null}

      {state.step === 'preparing' ? <Card.Description>Building and checking the transaction…</Card.Description> : null}
      {state.step === 'awaiting_wallet' ? (
        <Card.Description>Waiting for your approval in the wallet app…</Card.Description>
      ) : null}
      {state.step === 'submitting' ? <Card.Description>Sending signed transaction…</Card.Description> : null}

      {state.step === 'error' ? (
        <>
          <Text className="text-sm text-danger">{state.message}</Text>
          <Button onPress={reset} variant="outline">
            {state.retryable ? 'Start over' : 'Close'}
          </Button>
        </>
      ) : null}

      {liveSell ? (
        <View className="gap-2">
          <View className="flex-row items-center justify-between">
            <Text className="font-mono text-neutral-900 dark:text-white">{ellipsify(liveSell.signature, 8)}</Text>
            <Chip
              color={liveSell.status === 'failed' ? 'danger' : liveSell.status === 'finalized' ? 'success' : 'default'}
              size="sm"
              variant="soft"
            >
              {liveSell.status}
            </Chip>
          </View>
          {liveSell.error ? <Text className="text-sm text-danger">{liveSell.error}</Text> : null}
          {liveSell.status === 'submitted' || liveSell.status === 'confirmed' ? (
            <Text className="text-xs text-neutral-500">
              {liveSell.status === 'submitted'
                ? 'Sent to the network, waiting for confirmation. A sent transaction can still fail; do not assume it succeeded.'
                : 'Confirmed; waiting for finalization.'}
            </Text>
          ) : null}
          <Button
            isDisabled={!explorerTxUrl(liveSell.signature)}
            onPress={() => {
              const url = explorerTxUrl(liveSell.signature, 'mainnet')
              if (url) void Linking.openURL(url)
            }}
            size="sm"
            variant="ghost"
          >
            View on Solscan (mainnet)
          </Button>
          <Button onPress={reset} size="sm" variant="outline">
            Done
          </Button>
        </View>
      ) : null}
    </Card>
  )
}

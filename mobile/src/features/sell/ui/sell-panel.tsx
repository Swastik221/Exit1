import { type ReactNode, useEffect, useRef, useState } from 'react'
import { Linking, Pressable, Text, View } from 'react-native'

import { b, Button, KV, Label, type } from '@/features/exit-ui/brutal'
import { pct, usd } from '@/features/exit-ui/format'
import { ice } from '@/features/ice'
import { useSellFlow, useSellStatus } from '@/features/sell/data-access/use-sell-flow'
import { formatUnits, portionOfAmount } from '@/features/sell/util/amounts'
import { explorerTxUrl } from '@/features/sell/util/explorer'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import type { Holding } from '@/lib/api/types'

const PORTIONS = [25, 50, 100] as const
type Portion = (typeof PORTIONS)[number]

const USDC_MINT = 'EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v'
const outputToken = (mint: string) =>
  mint === USDC_MINT ? { symbol: 'USDC', decimals: 6 } : { symbol: 'SOL', decimals: 9 }

/** Quotes are refreshed silently at this age, well inside the blockhash lifetime (build spec). */
const REFRESH_AT_S = 45

function Row({ label, value, strong, last }: { label: string; value: string; strong?: boolean; last?: boolean }) {
  return <KV label={label} last={last} strong={strong} value={value} />
}

/** A ruled table block. */
function Table({ children }: { children: ReactNode }) {
  return (
    <View style={{ backgroundColor: ice.surface, borderColor: ice.ink, borderWidth: b.rule, paddingHorizontal: 12 }}>
      {children}
    </View>
  )
}

/** Quote lifetime as a bar that drains; it turns alarm in the last 10 seconds. */
function Countdown({ left, total, refreshIn }: { left: number; total: number; refreshIn: number | null }) {
  const frac = total > 0 ? Math.max(0, Math.min(1, left / total)) : 0
  const urgent = left <= 10
  return (
    <View style={{ gap: 6 }}>
      <View style={{ flexDirection: 'row', justifyContent: 'space-between' }}>
        <Label color={urgent ? ice.alarm : ice.ink}>Quote valid {left}s</Label>
        <Label color={ice.muted}>{refreshIn == null ? 'Refreshing' : `Refresh in ${refreshIn}s`}</Label>
      </View>
      <View style={{ backgroundColor: ice.surface, borderColor: ice.ink, borderWidth: b.rule, height: 12 }}>
        <View style={{ backgroundColor: urgent ? ice.alarm : ice.ink, height: '100%', width: `${frac * 100}%` }} />
      </View>
    </View>
  )
}

/** Ticks once a second while active. */
function useNow(active: boolean) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) return
    const t = setInterval(() => setNow(Date.now()), 250) // sub-second so the countdown starts promptly
    return () => clearInterval(t)
  }, [active])
  return now
}

function portionCost(holding: Holding, p: Portion): number | null {
  const c = holding.exitCostPct
  if (!c) return null
  return p === 25 ? c.at25 : p === 50 ? c.at50 : c.atFull
}

/** Sell sheet: amount, live quote, modelled vs live cost, slippage and why, countdown, sign. */
export function SellPanel({
  holding,
  symbol,
  alertId,
  autoQuote = false,
}: {
  holding: Holding
  symbol: string
  /** The alert the user tapped, recorded on the sell. */
  alertId?: number
  /** Opened from an alert: fetch the route for the whole position at once. */
  autoQuote?: boolean
}) {
  const [percent, setPercent] = useState<Portion>(100)
  if (holding.demo) return <DemoSellSheet holding={holding} percent={percent} setPercent={setPercent} symbol={symbol} />
  return (
    <LiveSellSheet
      alertId={alertId}
      autoQuote={autoQuote}
      holding={holding}
      percent={percent}
      setPercent={setPercent}
      symbol={symbol}
    />
  )
}

/** Segmented control: three joined cells, the chosen one filled ink. */
function PortionPicker({ percent, setPercent }: { percent: Portion; setPercent: (p: Portion) => void }) {
  return (
    <View style={{ gap: 6 }}>
      <Label>Amount</Label>
      <View style={{ borderColor: ice.ink, borderWidth: b.rule, flexDirection: 'row' }}>
        {PORTIONS.map((p, i) => {
          const on = percent === p
          return (
            <Pressable
              accessibilityRole="button"
              accessibilityState={{ selected: on }}
              key={p}
              onPress={() => setPercent(p)}
              style={{
                alignItems: 'center',
                backgroundColor: on ? ice.ink : ice.surface,
                borderLeftColor: ice.ink,
                borderLeftWidth: i === 0 ? 0 : b.rule,
                flex: 1,
                paddingVertical: 11,
              }}
            >
              <Text style={[type.label, { color: on ? '#FFFFFF' : ice.ink, fontSize: 13 }]}>
                {p === 100 ? 'All' : `${p}%`}
              </Text>
            </Pressable>
          )
        })}
      </View>
    </View>
  )
}

/** Demo: a simulated quote from the modelled pool, clearly labelled. Nothing can be signed. */
function DemoSellSheet({
  holding,
  percent,
  setPercent,
  symbol,
}: {
  holding: Holding
  percent: Portion
  setPercent: (p: Portion) => void
  symbol: string
}) {
  const cost = portionCost(holding, percent)
  const value = holding.valueUsd != null ? (holding.valueUsd * percent) / 100 : null
  const out = value != null && cost != null ? value * (1 - cost / 100) : null
  return (
    <View style={{ gap: 12 }}>
      <PortionPicker percent={percent} setPercent={setPercent} />
      <Table>
        <Row label="You sell" value={`${percent === 100 ? 'All' : `${percent}%`} of your ${symbol}`} />
        <Row label="Simulated USDC out" strong value={usd(out)} />
        <Row label="Modelled exit cost" last value={pct(cost)} />
      </Table>
      <Text style={type.note}>
        Simulated quote from the replayed pool. Demo positions cannot be sold and no transaction will be signed.
      </Text>
      <Button isDisabled>Get off the ice</Button>
    </View>
  )
}

function LiveSellSheet({
  holding,
  percent,
  setPercent,
  symbol,
  alertId,
  autoQuote,
}: {
  holding: Holding
  percent: Portion
  setPercent: (p: Portion) => void
  symbol: string
  alertId?: number
  autoQuote: boolean
}) {
  const { state, getQuote, refreshQuote, approve, reset } = useSellFlow(holding.mint, alertId)
  const recorded = state.step === 'sent' && state.sell ? state.sell.signature : null
  const status = useSellStatus(recorded)
  const quote = 'quote' in state ? state.quote : undefined
  const out = quote ? outputToken(quote.outputMint) : outputToken(USDC_MINT)
  const needsAck = !!quote?.assessment?.requiresAcknowledgement
  // Acknowledgement belongs to ONE quote: a new (or refreshed) quote starts unacknowledged.
  const [ackQuoteId, setAckQuoteId] = useState<string | null>(null)
  const acknowledged = !!quote && ackQuoteId === quote.quoteId

  // Build at tap time: opened from an alert, the route for the whole position is fetched at once.
  const autoQuoted = useRef(false)
  useEffect(() => {
    if (autoQuote && !autoQuoted.current && state.step === 'idle') {
      autoQuoted.current = true
      void getQuote(portionOfAmount(holding.amount, 100))
    }
  }, [autoQuote, getQuote, holding.amount, state.step])

  // Visible countdown; silent refresh at 45s (or earlier if the backend's window is shorter).
  const reviewing = state.step === 'review'
  const now = useNow(reviewing)
  const quotedAt = quote ? Date.parse(quote.quotedAt) : 0
  const expiresAt = quote ? Date.parse(quote.expiresAt) : 0
  const age = reviewing ? Math.max(0, Math.floor((now - quotedAt) / 1000)) : 0
  const left = reviewing ? Math.max(0, Math.ceil((expiresAt - now) / 1000)) : 0
  const refreshAt = quote
    ? Math.min(REFRESH_AT_S, Math.max(5, Math.floor((expiresAt - quotedAt) / 1000) - 15))
    : REFRESH_AT_S
  useEffect(() => {
    if (reviewing && age >= refreshAt) void refreshQuote()
  }, [age, refreshAt, refreshQuote, reviewing])

  const modelled = quote?.assessment?.engineCostPct ?? portionCost(holding, percent)
  const live = quote ? Number(quote.priceImpactPct) * 100 : null
  const sell = status.data ?? (state.step === 'sent' ? state.sell : null)
  const signature = state.step === 'sent' || state.step === 'recording' ? state.signature : null

  const breaking = holding.thickness != null && holding.thickness < 15

  return (
    <View style={{ gap: 14 }}>
      {state.step === 'idle' || state.step === 'quoting' ? (
        <>
          <Table>
            <Row label="Balance" value={`${holding.uiAmount} ${symbol}`} />
            <Row label="Into" last value="USDC via Jupiter" />
          </Table>
          <PortionPicker percent={percent} setPercent={setPercent} />
          <Button
            isDisabled={state.step === 'quoting'}
            onPress={() => void getQuote(portionOfAmount(holding.amount, percent))}
          >
            {state.step === 'quoting' ? 'Getting a live route' : 'Get live quote'}
          </Button>
          <Text style={type.note}>Your wallet signs and sends the transaction. EXIT never holds a key.</Text>
        </>
      ) : null}

      {quote && state.step !== 'sent' ? (
        <View style={{ gap: 6 }}>
          <Label>Live quote</Label>
          <Table>
            <Row label="You sell" value={`${formatUnits(quote.inAmount, holding.decimals)} ${symbol}`} />
            <Row
              label="You receive (est.)"
              strong
              value={`${formatUnits(quote.outAmount, out.decimals)} ${out.symbol}`}
            />
            <Row label="Minimum received" value={`${formatUnits(quote.minOutAmount, out.decimals)} ${out.symbol}`} />
            <Row label="Exit cost, modelled" value={pct(modelled)} />
            <Row label="Exit cost, live route" value={pct(live, 2)} />
            <KV
              caption={quote.slippageReason || undefined}
              label="Slippage limit"
              value={pct(quote.slippageBps / 100, 2)}
            />
            <Row label="Route" last value={quote.routeLabel || 'Jupiter'} />
          </Table>
        </View>
      ) : null}

      {reviewing ? (
        <Countdown
          left={left}
          refreshIn={age >= refreshAt ? null : refreshAt - age}
          total={Math.max(1, Math.round((expiresAt - quotedAt) / 1000))}
        />
      ) : null}

      {reviewing && quote?.assessment?.warnings.length ? (
        <View style={{ borderColor: ice.alarm, borderWidth: b.rule }}>
          <View style={{ backgroundColor: ice.alarm, paddingHorizontal: 12, paddingVertical: 6 }}>
            <Label color="#FFFFFF">Warnings</Label>
          </View>
          <View style={{ backgroundColor: ice.surface, gap: 6, padding: 12 }}>
            {quote.assessment.warnings.map((w) => (
              <Text key={w.code} style={type.small}>
                {w.message}
              </Text>
            ))}
          </View>
        </View>
      ) : null}

      {reviewing ? (
        <>
          {needsAck ? (
            <Button
              onPress={() => setAckQuoteId(acknowledged ? null : (quote?.quoteId ?? null))}
              variant={acknowledged ? 'primary' : 'outline'}
            >
              {acknowledged ? 'Warnings understood' : 'I understand these warnings'}
            </Button>
          ) : null}
          <Button
            isDisabled={needsAck && !acknowledged}
            onPress={() => void approve(needsAck && acknowledged)}
            tone={breaking ? 'alarm' : 'default'}
          >
            Get off the ice
          </Button>
          <Text style={type.note}>
            Opens your wallet. You approve the transaction there and the wallet sends it; EXIT cannot sign for you.
          </Text>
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

      {state.step === 'awaiting_wallet' ? <Status text="Waiting for your approval in the wallet." /> : null}
      {state.step === 'recording' ? <Status text="Sent by your wallet. Recording it." /> : null}

      {state.step === 'error' ? (
        <View style={{ gap: 10 }}>
          <View style={{ borderColor: ice.alarm, borderWidth: b.rule, padding: 12 }}>
            <Text style={[type.small, { color: ice.alarm, fontWeight: '700' }]}>{state.message}</Text>
          </View>
          <Button onPress={reset} variant="outline">
            {state.retryable ? 'Start over' : 'Close'}
          </Button>
        </View>
      ) : null}

      {state.step === 'sent' && signature ? (
        <View style={{ gap: 10 }}>
          <View style={{ backgroundColor: ice.ink, paddingHorizontal: 12, paddingVertical: 10 }}>
            <Text style={{ color: '#FFFFFF', fontSize: 18, fontWeight: '900' }}>
              {sell?.confirmed ? 'Off the ice.' : sell?.status === 'failed' ? 'The sell failed.' : 'Sent.'}
            </Text>
          </View>
          <Table>
            <Row label="Signature" value={ellipsify(signature, 8)} />
            {sell ? (
              <>
                <Row
                  label="Status"
                  last={!(sell.confirmed && (sell.outUsdc != null || sell.slot != null))}
                  value={sell.confirmed ? 'Landed' : sell.status === 'failed' ? 'Failed' : 'Waiting for confirmation'}
                />
                {sell.confirmed && sell.outUsdc != null ? (
                  <Row label="USDC received" last strong value={`${sell.outUsdc.toFixed(2)} USDC`} />
                ) : null}
                {sell.confirmed && sell.outUsdc == null && sell.slot != null ? (
                  <Row
                    label="Received (quoted)"
                    last
                    strong
                    value={`${formatUnits(sell.outAmount, outputToken(sell.outputMint).decimals)} ${outputToken(sell.outputMint).symbol}`}
                  />
                ) : null}
              </>
            ) : null}
          </Table>
          {sell?.error ? <Text style={[type.small, { color: ice.alarm }]}>{sell.error}</Text> : null}
          {!sell ? (
            <Text style={type.note}>
              Your wallet sent the transaction, but EXIT could not record it. Check it on the explorer.
            </Text>
          ) : null}
          <View style={{ flexDirection: 'row', gap: 10 }}>
            <Button
              flex
              isDisabled={!explorerTxUrl(signature)}
              onPress={() => {
                const url = explorerTxUrl(signature, 'mainnet')
                if (url) void Linking.openURL(url)
              }}
              size="sm"
              variant="outline"
            >
              Explorer
            </Button>
            <Button flex onPress={reset} size="sm">
              Done
            </Button>
          </View>
        </View>
      ) : null}
    </View>
  )
}

function Status({ text }: { text: string }) {
  return (
    <View
      style={{
        alignItems: 'center',
        borderColor: ice.ink,
        borderStyle: 'dashed',
        borderWidth: b.rule,
        flexDirection: 'row',
        gap: 10,
        padding: 12,
      }}
    >
      <View style={{ backgroundColor: ice.ink, height: 10, width: 10 }} />
      <Text style={[type.small, { flex: 1, fontWeight: '600' }]}>{text}</Text>
    </View>
  )
}

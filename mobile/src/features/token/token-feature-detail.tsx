import { isAddress } from '@solana/kit'
import { useEffect, useRef, useState } from 'react'
import { Modal, Pressable, ScrollView, Text, View } from 'react-native'

import { useApiWallet } from '@/features/auth/data-access/auth-provider'
import {
  useBackendHealth,
  useCreateWatch,
  useDeleteWatch,
  useHoldings,
  useTokenDetail,
} from '@/features/exit/data-access/exit-queries'
import { Attribution } from '@/features/exit-ui/attribution'
import { b, Button, KV, Label, Panel, Rule, StatGrid, type } from '@/features/exit-ui/brutal'
import { DemoBanner } from '@/features/exit-ui/demo-banner'
import { exitLine, pct, usd } from '@/features/exit-ui/format'
import { ice, IceMeter, iceState } from '@/features/ice'
import { MonitorUiRiskChip } from '@/features/monitor/ui/monitor-ui-risk-chip'
import { SellPanel } from '@/features/sell/ui/sell-panel'
import { ShellUiPage } from '@/features/shell/ui/shell-ui-page'
import { TokenUiIntelligence } from '@/features/token/ui/token-ui-intelligence'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import { formatError } from '@/features/wallet/util/format-error'
import { exitApi } from '@/lib/api/exit-api'
import type { Holding, VerdictRow } from '@/lib/api/types'

/** Taps already reported to the backend in this app session. */
const reportedTaps = new Set<number>()

/** How long the pre-alert ice is shown before the cracks spread to the current thickness. */
const CRACK_DELAY_MS = 700

const severityColor: Record<VerdictRow['severity'], string> = {
  alarm: ice.alarm,
  ok: ice.good,
  unknown: ice.muted,
  warn: ice.ink,
}

/**
 * Token detail: the verdict. Reached from a row, a pasted mint, or a notification tap.
 * From a notification (alertId): the tap is recorded, the alert is shown first, the ice
 * cracks from its pre-alert thickness (fromThickness) to now, and the sell sheet opens
 * with a route for the whole position already being fetched.
 */
export function TokenFeatureDetail({
  mint,
  alertId,
  fromThickness,
}: {
  mint: string
  alertId?: number
  fromThickness?: number
}) {
  const highlightAlertId = alertId
  const health = useBackendHealth()
  const address = useApiWallet(health.data?.auth)
  const valid = isAddress(mint)
  const detail = useTokenDetail(mint, address)
  const isDemo = !!detail.data?.demoLabel
  // The demo breaks the ice about 20s in; poll fast enough that the position follows it.
  const holdings = useHoldings(address, isDemo ? 5_000 : 30_000)
  const createWatch = useCreateWatch(address ?? '')
  const deleteWatch = useDeleteWatch(address ?? '')
  const [sheetOpen, setSheetOpen] = useState(false)
  const [cracked, setCracked] = useState(fromThickness == null)
  const autoOpened = useRef(false)

  const token = detail.data
  const holding = holdings.data?.find((h) => h.mint === mint)
  const symbol = token?.symbol || holding?.symbol || ellipsify(mint, 4)
  // Position thickness when you hold it; otherwise the token's market-level ice.
  const thickness = holding ? holding.thickness : (token?.intelligence?.iceThickness ?? null)
  const alert = alertId ? token?.alerts.find((a) => a.id === alertId) : undefined

  // Record the tap once (latency budget: fired -> delivered -> tapped).
  useEffect(() => {
    if (!alertId || !address || reportedTaps.has(alertId)) return
    reportedTaps.add(alertId)
    void exitApi.token(mint, address, undefined, alertId).catch(() => reportedTaps.delete(alertId))
  }, [address, alertId, mint])

  // The cracks spread on an alert: show the pre-alert ice, then let it break to now.
  useEffect(() => {
    if (cracked || thickness == null) return
    const t = setTimeout(() => setCracked(true), CRACK_DELAY_MS)
    return () => clearTimeout(t)
  }, [cracked, thickness])
  const shownThickness = cracked ? thickness : (fromThickness ?? thickness)

  // From an alert: open the sell sheet with the route being built, once the position is known.
  useEffect(() => {
    if (!alertId || autoOpened.current || !holding || !cracked) return
    autoOpened.current = true
    const t = setTimeout(() => setSheetOpen(true), 1_600) // after the crack animation
    return () => clearTimeout(t)
  }, [alertId, cracked, holding])

  if (!valid) {
    return (
      <ShellUiPage>
        <Panel title="Invalid token address" tone="alarm">
          <Text selectable style={type.mono}>
            {mint}
          </Text>
        </Panel>
      </ShellUiPage>
    )
  }

  const breaking = iceState(shownThickness) === 'breaking'

  return (
    <ShellUiPage>
      <DemoBanner label={token?.demoLabel} />

      {alert ? (
        <Panel aside={new Date(alert.createdAt).toLocaleTimeString()} title="Alert" tone="alarm">
          <Text style={[type.heading, { fontWeight: '700' }]}>{alert.reason}</Text>
        </Panel>
      ) : null}

      <View style={{ gap: 4 }}>
        <View style={{ alignItems: 'baseline', flexDirection: 'row', flexWrap: 'wrap', gap: 10 }}>
          <Text style={type.display}>{symbol}</Text>
          {token?.name ? <Text style={type.muted}>{token.name}</Text> : null}
        </View>
        <Text selectable style={[type.mono, { color: ice.muted, fontSize: 11 }]}>
          {mint}
        </Text>
      </View>

      <Panel aside={holding ? 'Your position' : 'Market'} title="Ice thickness" tone={breaking ? 'alarm' : 'ink'}>
        {detail.isPending ? <Text style={type.muted}>Reading the pools.</Text> : null}
        {detail.isError ? <Text style={[type.small, { color: ice.alarm }]}>{formatError(detail.error)}</Text> : null}

        <IceMeter seed={mint} size="hero" thickness={shownThickness} />
        {holding ? (
          <PositionSummary holding={holding} />
        ) : token ? (
          <Text style={type.body}>
            {token.safeSizeUsd != null
              ? `A sell of up to ${usd(token.safeSizeUsd)} costs under 2%.`
              : 'No market data for this token yet.'}
          </Text>
        ) : null}

        <View style={{ flexDirection: 'row', gap: 10, paddingTop: 4 }}>
          {/* The demo is switched on and off in Settings; unwatching here would silently end it. */}
          {address && token && !isDemo ? (
            token.watch ? (
              <Button
                flex
                isDisabled={deleteWatch.isPending}
                onPress={() => deleteWatch.mutate(token.watch!.id)}
                variant="outline"
              >
                Watching
              </Button>
            ) : (
              <Button
                flex
                isDisabled={createWatch.isPending}
                onPress={() => createWatch.mutate(mint)}
                variant="outline"
              >
                Watch
              </Button>
            )
          ) : null}
          <Button flex isDisabled={!holding} onPress={() => setSheetOpen(true)} tone={breaking ? 'alarm' : 'default'}>
            Get off the ice
          </Button>
        </View>
        {address && !holding && holdings.isSuccess ? (
          <Text style={type.note}>You do not hold this token in the connected wallet.</Text>
        ) : null}
      </Panel>

      {token && token.rows.length > 0 ? (
        <Panel aside={`${token.rows.length} checks`} gap={0} title="Why">
          {token.rows.map((r, i) => (
            <KV
              caption={`CoinGecko: ${r.field}`}
              color={severityColor[r.severity]}
              key={r.key}
              label={r.label}
              last={i === token.rows.length - 1 && token.pools.length === 0}
              value={r.value}
            />
          ))}
          {token.pools.length > 0 ? (
            <View style={{ gap: 6, paddingTop: 12 }}>
              <Label>Pools</Label>
              {token.pools.map((p) => (
                <View key={p.address} style={{ flexDirection: 'row', justifyContent: 'space-between' }}>
                  <Text style={[type.mono, { color: ice.muted }]}>
                    {p.dex} {ellipsify(p.address, 4)}
                  </Text>
                  <Text style={[type.number, { fontSize: 12 }]}>{usd(p.reserveUsd)}</Text>
                </View>
              ))}
            </View>
          ) : null}
        </Panel>
      ) : null}

      {token?.intelligence ? <TokenUiIntelligence intel={token.intelligence} /> : null}

      {token && token.alerts.length > 0 ? (
        <Panel aside={String(token.alerts.length)} gap={0} padded={false} title="Alerts">
          {token.alerts.map((a, i) => (
            <View
              key={a.id}
              style={{
                backgroundColor: a.id === highlightAlertId ? ice.iceFill : ice.surface,
                borderTopColor: ice.ink,
                borderTopWidth: i === 0 ? 0 : 1,
                gap: 4,
                padding: b.pad,
              }}
            >
              <View style={{ alignItems: 'center', flexDirection: 'row', justifyContent: 'space-between' }}>
                <Text style={[type.mono, { color: ice.muted, fontSize: 11 }]}>
                  {new Date(a.createdAt).toLocaleString()}
                </Text>
                <MonitorUiRiskChip level={a.level} />
              </View>
              <Text style={[type.small, { fontWeight: '600' }]}>{a.reason}</Text>
            </View>
          ))}
          <Text style={[type.note, { borderTopColor: ice.ink, borderTopWidth: b.rule, padding: b.pad }]}>
            Signals from on-chain data, not predictions or financial advice.
          </Text>
        </Panel>
      ) : null}

      <Attribution />

      {holding ? (
        <Modal animationType="slide" onRequestClose={() => setSheetOpen(false)} transparent visible={sheetOpen}>
          <Pressable
            accessibilityLabel="Close sell sheet"
            onPress={() => setSheetOpen(false)}
            style={{ backgroundColor: 'rgba(15,39,51,0.45)', flex: 1 }}
          />
          <View
            style={{
              backgroundColor: ice.background,
              borderTopColor: ice.ink,
              borderTopWidth: 3,
              maxHeight: '88%',
              paddingBottom: 24,
            }}
          >
            <View
              style={{
                alignItems: 'center',
                backgroundColor: ice.ink,
                flexDirection: 'row',
                justifyContent: 'space-between',
                paddingHorizontal: 16,
                paddingVertical: 12,
              }}
            >
              <Text style={{ color: '#FFFFFF', fontSize: 18, fontWeight: '900', letterSpacing: 0.5 }}>
                Get off the ice / {symbol}
              </Text>
              <Pressable
                accessibilityLabel="Close"
                accessibilityRole="button"
                hitSlop={10}
                onPress={() => setSheetOpen(false)}
              >
                <Text style={[type.label, { color: '#FFFFFF', textDecorationLine: 'underline' }]}>Close</Text>
              </Pressable>
            </View>
            <ScrollView contentContainerStyle={{ gap: 14, padding: 16 }} keyboardShouldPersistTaps="handled">
              <DemoBanner label={token?.demoLabel} />
              <SellPanel alertId={alertId} autoQuote={!!alertId} holding={holding} symbol={symbol} />
              <Attribution />
            </ScrollView>
          </View>
        </Modal>
      ) : null}
    </ShellUiPage>
  )
}

function PositionSummary({ holding }: { holding: Holding }) {
  const c = holding.exitCostPct
  return (
    <View style={{ gap: 10 }}>
      <Text style={type.body}>{exitLine(holding.valueUsd, holding.safeSizeUsd)}</Text>
      {c ? (
        <StatGrid
          items={[
            { label: 'Sell 25%', value: pct(c.at25), alarm: c.at25 >= 15 },
            { label: 'Sell 50%', value: pct(c.at50), alarm: c.at50 >= 15 },
            { label: 'Sell all', value: pct(c.atFull), alarm: c.atFull >= 15 },
          ]}
        />
      ) : null}
      <Rule color={ice.iceEdge} weight={1} />
      <View style={{ flexDirection: 'row', justifyContent: 'space-between' }}>
        <View>
          <Label color={ice.muted}>Position</Label>
          <Text style={[type.number, { fontSize: 16 }]}>{usd(holding.valueUsd)}</Text>
        </View>
        <View style={{ alignItems: 'flex-end' }}>
          <Label color={ice.muted}>Safe size</Label>
          <Text style={[type.number, { fontSize: 16 }]}>{usd(holding.safeSizeUsd)}</Text>
        </View>
      </View>
    </View>
  )
}

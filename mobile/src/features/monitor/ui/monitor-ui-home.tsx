import { useFocusEffect, useRouter } from 'expo-router'
import { useCallback } from 'react'
import { ActivityIndicator, Text, View } from 'react-native'

import { useCreateWatch, useDeleteWatch, useHoldingsResponse } from '@/features/exit/data-access/exit-queries'
import { Label, Panel, StatGrid, Tag, Toggle, type } from '@/features/exit-ui/brutal'
import { DemoBanner } from '@/features/exit-ui/demo-banner'
import { exitLine, pct, usd } from '@/features/exit-ui/format'
import { ice, IceMeter, iceState, iceStateLabel } from '@/features/ice'
import { ellipsify } from '@/features/wallet/util/ellipsify'
import { formatError } from '@/features/wallet/util/format-error'
import type { Holding } from '@/lib/api/types'

/** Home: every holding is a sheet of ice. Refetches on focus and every 60 seconds. */
export function MonitorUiHome({ wallet }: { wallet: string }) {
  const holdings = useHoldingsResponse(wallet, 60_000)
  const { refetch } = holdings

  useFocusEffect(
    useCallback(() => {
      void refetch()
    }, [refetch]),
  )

  if (holdings.isPending) {
    return (
      <Panel title="Positions">
        <View style={{ alignItems: 'center', flexDirection: 'row', gap: 10 }}>
          <ActivityIndicator color={ice.ink} />
          <Text style={type.muted}>Reading your holdings and their pools.</Text>
        </View>
      </Panel>
    )
  }
  if (holdings.isError) {
    return (
      <Panel title="Positions" tone="alarm">
        <Text style={[type.small, { color: ice.alarm }]}>{formatError(holdings.error)}</Text>
      </Panel>
    )
  }

  const items = holdings.data.items
  const measured = items.filter((h) => h.thickness != null)
  const worst = measured.reduce<Holding | null>((w, h) => (w == null || h.thickness! < w.thickness! ? h : w), null)

  return (
    <View style={{ gap: 18 }}>
      <DemoBanner label={holdings.data.demoLabel} />

      {worst ? <Headline holding={worst} /> : null}

      <View style={{ alignItems: 'baseline', flexDirection: 'row', justifyContent: 'space-between' }}>
        <Label>Positions / {items.length}</Label>
        <Text style={[type.note, { fontFamily: 'monospace' }]}>
          Updated {new Date(holdings.data.asOf).toLocaleTimeString()}
        </Text>
      </View>

      {items.length === 0 ? (
        <Panel>
          <Text style={type.heading}>No tokens in this wallet.</Text>
          <Text style={type.muted}>
            Start demo mode below, or in Settings, to replay a real liquidity removal against a sample position.
          </Text>
        </Panel>
      ) : (
        items.map((h) => <HoldingRow holding={h} key={h.mint} wallet={wallet} />)
      )}
    </View>
  )
}

function Headline({ holding }: { holding: Holding }) {
  const router = useRouter()
  const state = iceState(holding.thickness)
  const name = holding.symbol || ellipsify(holding.mint, 4)
  const breaking = state === 'breaking'
  return (
    <Panel
      accessibilityLabel={`Thinnest ice: ${iceStateLabel(state)} under ${name}`}
      aside={usd(holding.valueUsd)}
      onPress={() => router.push({ pathname: '/token/[mint]', params: { mint: holding.mint } })}
      title="Thinnest ice you stand on"
      tone={breaking ? 'alarm' : 'ink'}
    >
      <Text style={[type.display, breaking && { color: ice.alarm }]}>
        {iceStateLabel(state)} under {name}
      </Text>
      <IceMeter seed={holding.mint} size="hero" thickness={holding.thickness} />
      <Text style={type.body}>{exitLine(holding.valueUsd, holding.safeSizeUsd)}</Text>
    </Panel>
  )
}

function HoldingRow({ holding, wallet }: { holding: Holding; wallet: string }) {
  const router = useRouter()
  const createWatch = useCreateWatch(wallet)
  const deleteWatch = useDeleteWatch(wallet)
  const busy = createWatch.isPending || deleteWatch.isPending
  const name = holding.symbol || ellipsify(holding.mint, 4)
  const c = holding.exitCostPct

  return (
    <Panel
      accessibilityLabel={`${name}, ${usd(holding.valueUsd)}`}
      onPress={() => router.push({ pathname: '/token/[mint]', params: { mint: holding.mint } })}
    >
      <View style={{ alignItems: 'flex-start', flexDirection: 'row', gap: 12 }}>
        <View style={{ flex: 1, gap: 2 }}>
          <View style={{ alignItems: 'center', flexDirection: 'row', gap: 8 }}>
            <Text numberOfLines={1} style={[type.title, { flexShrink: 1, fontSize: 20 }]}>
              {name}
            </Text>
            {holding.demo ? <Tag tone="ink">Demo</Tag> : null}
          </View>
          {holding.name ? (
            <Text numberOfLines={1} style={type.note}>
              {holding.name}
            </Text>
          ) : null}
          <Text style={[type.number, { fontSize: 16 }]}>{usd(holding.valueUsd)}</Text>
        </View>
        <View style={{ alignItems: 'center', gap: 4 }}>
          <Toggle
            accessibilityLabel={holding.watched ? `Stop watching ${name}` : `Watch ${name}`}
            disabled={busy}
            onValueChange={(on) => {
              if (on) createWatch.mutate(holding.mint)
              else if (holding.watchId) deleteWatch.mutate(holding.watchId)
            }}
            value={holding.watched}
          />
          <Text style={[type.label, { color: holding.watched ? ice.ink : ice.muted, fontSize: 9 }]}>
            {holding.watched ? 'Watching' : 'Watch'}
          </Text>
        </View>
      </View>

      <IceMeter seed={holding.mint} size="row" thickness={holding.thickness} />
      <Text style={type.small}>{exitLine(holding.valueUsd, holding.safeSizeUsd)}</Text>
      {c ? (
        <StatGrid
          compact
          items={[
            { label: 'Exit 25%', value: pct(c.at25), alarm: c.at25 >= 15 },
            { label: 'Exit 50%', value: pct(c.at50), alarm: c.at50 >= 15 },
            { label: 'Exit all', value: pct(c.atFull), alarm: c.atFull >= 15 },
          ]}
        />
      ) : null}
    </Panel>
  )
}

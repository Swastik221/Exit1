import { Text, View } from 'react-native'

import { b, Label, Panel, type } from '@/features/exit-ui/brutal'
import { ice } from '@/features/ice'
import type { Intelligence, RiskStatus } from '@/lib/api/types'

const statusLabel: Record<RiskStatus, string> = {
  normal: 'Normal',
  elevated: 'Elevated',
  significant: 'Significant',
  critical: 'Critical',
  insufficient_data: 'Not enough data',
  stale_data: 'Data stale',
}

const usd = (n: number) =>
  n >= 1_000_000 ? `$${(n / 1e6).toFixed(2)}M` : n >= 1_000 ? `$${(n / 1e3).toFixed(1)}k` : `$${n.toFixed(0)}`

/** A withdrawal shown as a signed change in pool liquidity (price moves removed). */
function change(n: number | null): string {
  if (n == null) return '-'
  const sign = n > 0 ? '-' : n < 0 ? '+' : ''
  return `${sign}${Math.abs(n).toFixed(1)}%`
}

/**
 * The trend behind the ice: price-adjusted liquidity change per window, and
 * where the data came from. Never shows the raw liquidity index.
 */
export function TokenUiIntelligence({ intel }: { intel: Intelligence }) {
  const status = intel.classification.status
  const alarm = status === 'significant' || status === 'critical'
  const age = intel.freshness.ageSeconds
  const pools = intel.liquidity.poolCount
  const coverage = intel.dataQuality.poolCoverage
  const freshness = intel.freshness.status === 'fresh' ? 'updated' : `data ${intel.freshness.status}`
  const meta = [
    `Confidence ${intel.dataQuality.confidence}`,
    coverage != null && coverage < 1 ? `${Math.round(coverage * 100)}% of pool liquidity observed` : null,
    `${freshness}${age != null ? ` ${Math.round(age)}s ago` : ''}`,
    intel.demo ? 'replayed demo data' : null,
  ]
    .filter(Boolean)
    .join(' / ')

  return (
    <Panel aside={statusLabel[status]} title="Liquidity trend" tone={alarm ? 'alarm' : 'default'}>
      <View style={{ borderColor: ice.ink, borderWidth: b.rule, flexDirection: 'row' }}>
        {intel.trend.map((w, i) => (
          <View
            key={w.window}
            style={{
              alignItems: 'center',
              borderLeftColor: ice.ink,
              borderLeftWidth: i === 0 ? 0 : b.rule,
              flex: 1,
              gap: 2,
              paddingVertical: 8,
            }}
          >
            <Text style={[type.number, { fontSize: 15, fontWeight: '900' }]}>{change(w.withdrawalPct)}</Text>
            <Label color={ice.muted}>{w.window}</Label>
          </View>
        ))}
      </View>
      <Text style={type.note}>
        Pool liquidity {usd(intel.liquidity.usd)} across {pools} {pools === 1 ? 'pool' : 'pools'}. Changes are
        price-adjusted: a price move alone does not show here.
      </Text>

      {intel.classification.explanation.map((line) => (
        <Text key={line} style={type.small}>
          {line}
        </Text>
      ))}

      <Text
        style={[type.note, { borderTopColor: ice.iceEdge, borderTopWidth: 1, fontFamily: 'monospace', paddingTop: 8 }]}
      >
        {meta}
      </Text>
      <Text style={type.note}>{intel.disclaimer}</Text>
    </Panel>
  )
}

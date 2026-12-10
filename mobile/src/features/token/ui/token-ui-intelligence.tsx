import { Card } from 'heroui-native/card'
import { Chip } from 'heroui-native/chip'
import { Text, View } from 'react-native'

import type { Intelligence, RiskStatus } from '@/lib/api/types'

const statusChip: Record<RiskStatus, { color: 'default' | 'success' | 'warning' | 'danger'; label: string }> = {
  normal: { color: 'success', label: 'Normal' },
  elevated: { color: 'warning', label: 'Elevated' },
  significant: { color: 'danger', label: 'Significant' },
  critical: { color: 'danger', label: 'Critical' },
  insufficient_data: { color: 'default', label: 'Not enough data' },
  stale_data: { color: 'default', label: 'Data stale' },
}

const usd = (n: number) =>
  n >= 1_000_000 ? `$${(n / 1e6).toFixed(2)}M` : n >= 1_000 ? `$${(n / 1e3).toFixed(1)}k` : `$${n.toFixed(0)}`

const pct = (n: number | null) => (n == null ? '—' : `${n > 0 ? '−' : n < 0 ? '+' : ''}${Math.abs(n).toFixed(1)}%`)

/** Read-only summary of the backend's liquidity intelligence (M3). */
export function TokenUiIntelligence({ intel }: { intel: Intelligence }) {
  const chip = statusChip[intel.classification.status]
  const age = intel.freshness.ageSeconds
  return (
    <Card className="gap-3 p-4">
      <View className="flex-row items-center justify-between">
        <Card.Title>Liquidity intelligence</Card.Title>
        <Chip color={chip.color} size="sm" variant="soft">
          {chip.label}
        </Chip>
      </View>

      <View className="flex-row justify-between">
        <View>
          <Text className="text-xs text-neutral-500">Ice thickness</Text>
          <Text className="text-xl font-semibold text-neutral-900 dark:text-white">
            {intel.iceThickness == null ? '—' : `${Math.round(intel.iceThickness)}/100`}
          </Text>
          <Text className="text-xs text-neutral-500">{intel.iceLabel}</Text>
        </View>
        <View className="items-end">
          <Text className="text-xs text-neutral-500">Safe exit (≤{intel.exit.maxCostPct}% cost)</Text>
          <Text className="text-xl font-semibold text-neutral-900 dark:text-white">
            {intel.exit.safeExitUsd == null ? '—' : usd(intel.exit.safeExitUsd)}
          </Text>
          <Text className="text-xs text-neutral-500">
            Liquidity {usd(intel.liquidity.usd)} · {intel.liquidity.poolCount} pool(s)
          </Text>
        </View>
      </View>

      <View className="flex-row justify-between">
        {intel.trend.map((w) => (
          <View className="items-center" key={w.window}>
            <Text className="text-xs text-neutral-500">Liquidity {w.window}</Text>
            <Text className="text-neutral-900 dark:text-white">{pct(w.withdrawalPct)}</Text>
          </View>
        ))}
      </View>

      {intel.exit.estimates.length > 0 ? (
        <Text className="text-xs text-neutral-600 dark:text-neutral-300">
          EXIT pool-model exit cost (not an execution quote; Jupiter may use venues this model does not see):{' '}
          {intel.exit.estimates.map((e) => `${usd(e.sizeUsd)} → ${e.costPct.toFixed(1)}%`).join(' · ')}
        </Text>
      ) : null}

      {intel.classification.explanation.map((line) => (
        <Text className="text-sm text-neutral-700 dark:text-neutral-200" key={line}>
          {line}
        </Text>
      ))}

      <Text className="text-xs text-neutral-500">
        Data confidence: {intel.dataQuality.confidence}
        {intel.dataQuality.poolCoverage != null && intel.dataQuality.poolCoverage < 1
          ? ` · ${Math.round(intel.dataQuality.poolCoverage * 100)}% of recent pool liquidity observed`
          : ''}
      </Text>

      <Text className="text-xs text-neutral-500">
        {intel.freshness.status === 'fresh' ? 'Updated' : `Data ${intel.freshness.status}`}
        {age != null ? ` ${Math.round(age)}s ago` : ''} · {intel.demo ? 'SIMULATED demo data' : intel.source}.{' '}
        {intel.disclaimer}
      </Text>
    </Card>
  )
}

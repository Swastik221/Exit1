import { Chip } from 'heroui-native/chip'

import type { RiskLevel } from '@/lib/api/types'

const riskChip: Record<RiskLevel, { color: 'default' | 'warning' | 'danger'; label: string }> = {
  low: { color: 'default', label: 'Low' },
  elevated: { color: 'warning', label: 'Elevated' },
  high: { color: 'danger', label: 'High' },
  critical: { color: 'danger', label: 'Critical' },
}

export function MonitorUiRiskChip({ level }: { level: RiskLevel }) {
  const { color, label } = riskChip[level]
  return (
    <Chip color={color} size="sm" variant="soft">
      {label}
    </Chip>
  )
}

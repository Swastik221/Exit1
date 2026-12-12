import { Tag } from '@/features/exit-ui/brutal'
import type { RiskLevel } from '@/lib/api/types'

const label: Record<RiskLevel, string> = { low: 'Low', elevated: 'Elevated', high: 'High', critical: 'Critical' }

/** Exactly one alarm colour: only high and critical use it. */
export function MonitorUiRiskChip({ level }: { level: RiskLevel }) {
  return <Tag tone={level === 'high' || level === 'critical' ? 'alarm' : 'default'}>{label[level]}</Tag>
}

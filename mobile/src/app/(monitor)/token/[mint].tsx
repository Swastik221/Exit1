import { useLocalSearchParams } from 'expo-router'

import { TokenFeatureDetail } from '@/features/token/token-feature-detail'

export default function TokenDetailScreen() {
  const { mint, alertId } = useLocalSearchParams<{ mint: string; alertId?: string }>()
  const highlight = alertId ? Number(alertId) : undefined
  return (
    <TokenFeatureDetail highlightAlertId={Number.isInteger(highlight) ? highlight : undefined} mint={String(mint)} />
  )
}

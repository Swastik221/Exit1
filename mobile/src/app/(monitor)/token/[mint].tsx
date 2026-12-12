import { useLocalSearchParams } from 'expo-router'

import { TokenFeatureDetail } from '@/features/token/token-feature-detail'

export default function TokenDetailScreen() {
  const { mint, alertId, from } = useLocalSearchParams<{ mint: string; alertId?: string; from?: string }>()
  const id = alertId ? Number(alertId) : NaN
  const before = from ? Number(from) : NaN
  return (
    <TokenFeatureDetail
      alertId={Number.isInteger(id) && id > 0 ? id : undefined}
      fromThickness={Number.isFinite(before) && before >= 0 && before <= 100 ? before : undefined}
      mint={String(mint)}
    />
  )
}

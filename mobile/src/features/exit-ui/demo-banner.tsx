import { Text, View } from 'react-native'

import { b, type } from '@/features/exit-ui/brutal'
import { ice } from '@/features/ice'

/** Mandatory, persistent disclosure while demo mode is on. */
export function DemoBanner({ label }: { label: string | null | undefined }) {
  if (!label) return null
  return (
    <View
      accessibilityRole="alert"
      style={{ backgroundColor: ice.ink, borderColor: ice.ink, borderWidth: b.rule, flexDirection: 'row' }}
    >
      <View style={{ backgroundColor: ice.surface, justifyContent: 'center', paddingHorizontal: 8 }}>
        <Text style={[type.label, { fontSize: 10 }]}>Demo</Text>
      </View>
      <Text
        style={{ color: '#FFFFFF', flex: 1, fontSize: 12, lineHeight: 17, paddingHorizontal: 10, paddingVertical: 8 }}
      >
        {label}
      </Text>
    </View>
  )
}

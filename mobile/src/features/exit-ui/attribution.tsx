import { Linking, Pressable, Text, View } from 'react-native'

import { b, type } from '@/features/exit-ui/brutal'
import { ice } from '@/features/ice'

const COINGECKO_URL = 'https://www.coingecko.com/en/api'

/** Required on every screen that shows CoinGecko data. Text only: no CoinGecko brand mark. */
export function Attribution() {
  return (
    <View style={{ borderTopColor: ice.ink, borderTopWidth: b.rule, paddingTop: 10 }}>
      <Pressable
        accessibilityRole="link"
        hitSlop={8}
        onPress={() => void Linking.openURL(COINGECKO_URL)}
        style={{ alignSelf: 'flex-start' }}
      >
        <Text style={[type.label, { color: ice.ink, textDecorationLine: 'underline', textTransform: 'none' }]}>
          Data by CoinGecko
        </Text>
      </Pressable>
    </View>
  )
}

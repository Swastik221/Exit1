import { ScrollView, View } from 'react-native'
import type { PropsWithChildren } from 'react'

import { b } from '@/features/exit-ui/brutal'
import { ice } from '@/features/ice'

type ShellUiPageProps = PropsWithChildren<{
  centered?: boolean
  contentClassName?: string
  contentContainerClassName?: string
}>

/** Every screen: a hard ink rule under the header, then a ruled column of blocks. */
export function ShellUiPage({ centered, children }: ShellUiPageProps) {
  return (
    <View style={{ backgroundColor: ice.background, borderTopColor: ice.ink, borderTopWidth: b.rule, flex: 1 }}>
      <ScrollView
        contentContainerStyle={{
          flexGrow: 1,
          gap: 18,
          justifyContent: centered ? 'center' : undefined,
          paddingBottom: 32,
          paddingHorizontal: 16,
          paddingTop: 16,
        }}
        contentInsetAdjustmentBehavior="automatic"
        keyboardShouldPersistTaps="handled"
      >
        {children}
      </ScrollView>
    </View>
  )
}

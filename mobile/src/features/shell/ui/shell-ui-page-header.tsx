import Ionicons from '@expo/vector-icons/Ionicons'
import type { ComponentProps, ReactNode } from 'react'
import { Text, View } from 'react-native'

export function ShellUiPageHeader({
  description = null,
  icon = null,
  title,
}: {
  description?: ReactNode | string
  icon?: ReactNode
  title: string
}) {
  return (
    <View className="gap-2">
      <View className="flex-row items-center gap-3">
        {icon}
        <Text className="flex-1 text-3xl font-semibold text-neutral-900 dark:text-white">{title}</Text>
      </View>
      {typeof description === 'string' ? (
        <Text className="text-base leading-6 text-neutral-600 dark:text-neutral-300">{description}</Text>
      ) : (
        description
      )}
    </View>
  )
}

export function ShellUiHeaderTitle({
  foregroundColor,
  icon,
  tintColor,
  title,
}: {
  foregroundColor: string
  icon: ComponentProps<typeof Ionicons>['name']
  tintColor: string
  title: string
}) {
  // Brutalist wordmark: a solid ink square carrying the icon, then the title in heavy caps.
  return (
    <View style={{ alignItems: 'center', flexDirection: 'row', gap: 10 }}>
      <View
        style={{ alignItems: 'center', backgroundColor: tintColor, height: 28, justifyContent: 'center', width: 28 }}
      >
        <Ionicons color="#FFFFFF" name={icon} size={16} />
      </View>
      <Text
        style={{
          color: foregroundColor,
          fontSize: 20,
          fontWeight: '900',
          letterSpacing: 2,
          textTransform: 'uppercase',
        }}
      >
        {title}
      </Text>
    </View>
  )
}

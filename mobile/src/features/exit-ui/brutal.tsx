import type { ReactNode } from 'react'
import { Pressable, type StyleProp, Text, TextInput, type TextInputProps, View, type ViewStyle } from 'react-native'

import { ice } from '@/features/ice'

/**
 * EXIT's brutalist kit on the spec's ice palette: 2px ink rules, square
 * corners, hard offset shadows that sink when pressed, uppercase monospace
 * labels and heavy numerals. No gradients, no rounding, one alarm colour.
 */
export const b = {
  rule: 2,
  shadow: 4,
  pad: 14,
  mono: 'monospace',
} as const

export const type = {
  display: { color: ice.ink, fontSize: 34, fontWeight: '900', letterSpacing: -1, lineHeight: 38 },
  title: { color: ice.ink, fontSize: 22, fontWeight: '900', letterSpacing: -0.5 },
  heading: { color: ice.ink, fontSize: 17, fontWeight: '800' },
  body: { color: ice.ink, fontSize: 15, lineHeight: 21 },
  small: { color: ice.ink, fontSize: 13, lineHeight: 18 },
  muted: { color: ice.muted, fontSize: 13, lineHeight: 18 },
  note: { color: ice.muted, fontSize: 11, lineHeight: 15 },
  mono: { color: ice.ink, fontFamily: b.mono, fontSize: 12 },
  number: { color: ice.ink, fontFamily: b.mono, fontVariant: ['tabular-nums'], fontWeight: '700' },
  label: {
    color: ice.ink,
    fontFamily: b.mono,
    fontSize: 11,
    fontWeight: '700',
    letterSpacing: 1.2,
    textTransform: 'uppercase',
  },
} as const

/** Uppercase monospace caption. */
export function Label({ children, color = ice.ink }: { children: ReactNode; color?: string }) {
  return <Text style={[type.label, { color }]}>{children}</Text>
}

/** A solid ink block offset behind its sibling: the hard shadow. */
function HardShadow({ offset, color = ice.ink }: { offset: number; color?: string }) {
  return (
    <View
      pointerEvents="none"
      style={{ backgroundColor: color, bottom: 0, left: offset, position: 'absolute', right: 0, top: offset }}
    />
  )
}

export type PanelTone = 'default' | 'ink' | 'alarm'

/**
 * A bordered block with a hard shadow and an optional title bar.
 * tone 'ink' inverts the title bar (headlines); 'alarm' is for alerts only.
 */
export function Panel({
  title,
  aside,
  tone = 'default',
  children,
  onPress,
  accessibilityLabel,
  padded = true,
  gap = 10,
}: {
  title?: string
  aside?: ReactNode
  tone?: PanelTone
  children?: ReactNode
  onPress?: () => void
  accessibilityLabel?: string
  padded?: boolean
  gap?: number
}) {
  const edge = tone === 'alarm' ? ice.alarm : ice.ink
  const barFill = tone === 'ink' ? ice.ink : tone === 'alarm' ? ice.alarm : ice.iceFill
  const barText = tone === 'default' ? ice.ink : '#FFFFFF'

  const face = (pressed: boolean) => (
    <View
      style={{
        backgroundColor: ice.surface,
        borderColor: edge,
        borderWidth: b.rule,
        transform: pressed ? [{ translateX: b.shadow }, { translateY: b.shadow }] : [],
      }}
    >
      {title ? (
        <View
          style={{
            alignItems: 'center',
            backgroundColor: barFill,
            borderBottomColor: edge,
            borderBottomWidth: b.rule,
            flexDirection: 'row',
            gap: 8,
            justifyContent: 'space-between',
            paddingHorizontal: 12,
            paddingVertical: 7,
          }}
        >
          <Label color={barText}>{title}</Label>
          {typeof aside === 'string' ? <Label color={barText}>{aside}</Label> : aside}
        </View>
      ) : null}
      <View style={{ gap, padding: padded ? b.pad : 0 }}>{children}</View>
    </View>
  )

  const frame: ViewStyle = { paddingBottom: b.shadow, paddingRight: b.shadow }
  if (onPress) {
    return (
      <Pressable accessibilityLabel={accessibilityLabel} accessibilityRole="button" onPress={onPress} style={frame}>
        {({ pressed }) => (
          <>
            <HardShadow offset={b.shadow} />
            {face(pressed)}
          </>
        )}
      </Pressable>
    )
  }
  return (
    <View style={frame}>
      <HardShadow offset={b.shadow} />
      {face(false)}
    </View>
  )
}

export type ButtonVariant = 'primary' | 'outline' | 'ghost'

/** Rectangular button; the face drops onto its shadow when pressed. */
export function Button({
  children,
  onPress,
  isDisabled = false,
  variant = 'primary',
  size = 'md',
  tone = 'default',
  flex = false,
  accessibilityLabel,
  style,
}: {
  children: ReactNode
  onPress?: () => void
  isDisabled?: boolean
  variant?: ButtonVariant
  size?: 'sm' | 'md'
  /** 'alarm' only for the rescue action while the ice is breaking. */
  tone?: 'default' | 'alarm'
  flex?: boolean
  accessibilityLabel?: string
  style?: StyleProp<ViewStyle>
}) {
  const strong = tone === 'alarm' ? ice.alarm : ice.ink
  if (variant === 'ghost') {
    return (
      <Pressable
        accessibilityLabel={accessibilityLabel}
        accessibilityRole="button"
        accessibilityState={{ disabled: isDisabled }}
        disabled={isDisabled}
        hitSlop={6}
        onPress={onPress}
        style={[{ alignItems: 'center', paddingVertical: 8 }, flex && { flex: 1 }, style]}
      >
        <Text style={[type.label, { color: isDisabled ? ice.muted : strong, textDecorationLine: 'underline' }]}>
          {children}
        </Text>
      </Pressable>
    )
  }

  const off = size === 'sm' ? 3 : b.shadow
  const fill = isDisabled ? ice.background : variant === 'primary' ? strong : ice.surface
  const fg = isDisabled ? ice.muted : variant === 'primary' ? '#FFFFFF' : strong
  return (
    <Pressable
      accessibilityLabel={accessibilityLabel}
      accessibilityRole="button"
      accessibilityState={{ disabled: isDisabled }}
      disabled={isDisabled}
      onPress={onPress}
      style={[{ paddingBottom: off, paddingRight: off }, flex && { flex: 1 }, style]}
    >
      {({ pressed }) => (
        <>
          {isDisabled ? null : <HardShadow offset={off} />}
          <View
            style={{
              alignItems: 'center',
              backgroundColor: fill,
              borderColor: isDisabled ? ice.iceEdge : strong,
              borderStyle: isDisabled ? 'dashed' : 'solid',
              borderWidth: b.rule,
              justifyContent: 'center',
              minHeight: size === 'sm' ? 38 : 52,
              paddingHorizontal: 12,
              transform: pressed ? [{ translateX: off }, { translateY: off }] : [],
            }}
          >
            <Text
              adjustsFontSizeToFit
              minimumFontScale={0.75}
              numberOfLines={1}
              style={{
                color: fg,
                fontSize: size === 'sm' ? 12 : 14,
                fontWeight: '900',
                letterSpacing: 1.2,
                textTransform: 'uppercase',
              }}
            >
              {children}
            </Text>
          </View>
        </>
      )}
    </Pressable>
  )
}

/** Square on/off switch: the knob jumps to the right and the track fills ink. */
export function Toggle({
  value,
  onValueChange,
  disabled = false,
  accessibilityLabel,
}: {
  value: boolean
  onValueChange: (v: boolean) => void
  disabled?: boolean
  accessibilityLabel: string
}) {
  return (
    <Pressable
      accessibilityLabel={accessibilityLabel}
      accessibilityRole="switch"
      accessibilityState={{ checked: value, disabled }}
      disabled={disabled}
      hitSlop={8}
      onPress={() => onValueChange(!value)}
      style={{
        backgroundColor: value ? ice.ink : ice.surface,
        borderColor: disabled ? ice.iceEdge : ice.ink,
        borderWidth: b.rule,
        height: 30,
        justifyContent: 'center',
        opacity: disabled ? 0.6 : 1,
        paddingHorizontal: 3,
        width: 56,
      }}
    >
      <View
        style={{
          alignSelf: value ? 'flex-end' : 'flex-start',
          backgroundColor: value ? ice.surface : ice.ink,
          height: 20,
          width: 20,
        }}
      />
    </Pressable>
  )
}

/** Inline square tag. */
export function Tag({ children, tone = 'default' }: { children: ReactNode; tone?: 'default' | 'ink' | 'alarm' }) {
  const fill = tone === 'alarm' ? ice.alarm : tone === 'ink' ? ice.ink : ice.surface
  const edge = tone === 'alarm' ? ice.alarm : ice.ink
  return (
    <View
      style={{
        backgroundColor: fill,
        borderColor: edge,
        borderWidth: b.rule,
        paddingHorizontal: 6,
        paddingVertical: 2,
      }}
    >
      <Text style={[type.label, { color: tone === 'default' ? ice.ink : '#FFFFFF', fontSize: 10 }]}>{children}</Text>
    </View>
  )
}

/** Ruled key/value line for data tables. */
export function KV({
  label,
  value,
  strong,
  color,
  caption,
  last,
}: {
  label: string
  value: ReactNode
  strong?: boolean
  color?: string
  caption?: string
  last?: boolean
}) {
  return (
    <View
      style={{
        borderBottomColor: ice.iceEdge,
        borderBottomWidth: last ? 0 : 1,
        gap: 2,
        paddingVertical: 8,
      }}
    >
      <View style={{ alignItems: 'baseline', flexDirection: 'row', gap: 12, justifyContent: 'space-between' }}>
        <Text style={[type.label, { color: ice.muted, flexShrink: 1 }]}>{label}</Text>
        <Text
          style={[
            type.number,
            { color: color ?? ice.ink, flex: 1, fontSize: strong ? 16 : 13, fontWeight: strong ? '900' : '700' },
            { textAlign: 'right' },
          ]}
        >
          {value}
        </Text>
      </View>
      {caption ? <Text style={[type.note, { fontFamily: b.mono, fontSize: 10 }]}>{caption}</Text> : null}
    </View>
  )
}

/** A row of numeric cells divided by ink rules. */
export function StatGrid({
  items,
  compact = false,
}: {
  items: { label: string; value: string; alarm?: boolean }[]
  compact?: boolean
}) {
  return (
    <View style={{ borderColor: ice.ink, borderWidth: b.rule, flexDirection: 'row' }}>
      {items.map((it, i) => (
        <View
          key={it.label}
          style={{
            backgroundColor: it.alarm ? ice.alarm : ice.surface,
            borderLeftColor: ice.ink,
            borderLeftWidth: i === 0 ? 0 : b.rule,
            flex: 1,
            gap: 2,
            paddingHorizontal: 8,
            paddingVertical: compact ? 6 : 10,
          }}
        >
          <Text
            style={[
              type.number,
              { color: it.alarm ? '#FFFFFF' : ice.ink, fontSize: compact ? 15 : 20, fontWeight: '900' },
            ]}
          >
            {it.value}
          </Text>
          <Text style={[type.label, { color: it.alarm ? '#FFFFFF' : ice.muted, fontSize: 10 }]}>{it.label}</Text>
        </View>
      ))}
    </View>
  )
}

/** Full-width ink rule. */
export function Rule({ color = ice.ink, weight = b.rule }: { color?: string; weight?: number }) {
  return <View style={{ backgroundColor: color, height: weight }} />
}

/** Square text field with an ink rule; the rule turns alarm when invalid. */
export function Field({ invalid, style, ...props }: TextInputProps & { invalid?: boolean }) {
  return (
    <TextInput
      placeholderTextColor={ice.muted}
      {...props}
      style={[
        {
          backgroundColor: ice.surface,
          borderColor: invalid ? ice.alarm : ice.ink,
          borderWidth: b.rule,
          color: ice.ink,
          fontFamily: b.mono,
          fontSize: 13,
          minHeight: 48,
          paddingHorizontal: 12,
        },
        style,
      ]}
    />
  )
}

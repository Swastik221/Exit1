import { useState } from 'react'
import { type LayoutChangeEvent, StyleSheet, Text, View } from 'react-native'

import { ice } from './ice-palette'
import { IceSheet } from './ice-sheet'
import { clampThickness, iceState, iceStateLabel } from './ice-state'

export type IceMeterSize = 'row' | 'hero'

const ROW_WIDTH = 72
const ROW_HEIGHT = 44
const HERO_ASPECT = 0.45

/** "Ice thickness 82 of 100, solid" or "Ice thickness unknown, no data". */
export function iceAccessibilityLabel(thickness: number | null): string {
  const t = clampThickness(thickness)
  const label = iceStateLabel(iceState(t)).toLowerCase()
  return t === null ? `Ice thickness unknown, ${label}` : `Ice thickness ${Math.round(t)} of 100, ${label}`
}

export function IceMeter({
  thickness,
  seed,
  size = 'row',
  animate = true,
}: {
  thickness: number | null
  seed: string
  size?: IceMeterSize
  animate?: boolean
}) {
  const [heroWidth, setHeroWidth] = useState(0)
  const t = clampThickness(thickness)
  const state = iceState(t)
  const label = iceStateLabel(state)
  const value = t === null ? null : Math.round(t)
  const labelColor = state === 'breaking' ? ice.alarm : state === 'unknown' ? ice.muted : ice.ink
  const a11y = iceAccessibilityLabel(t)

  if (size === 'hero') {
    const onLayout = (e: LayoutChangeEvent) => {
      const w = Math.round(e.nativeEvent.layout.width)
      if (w !== heroWidth) setHeroWidth(w)
    }
    const heroHeight = Math.round(heroWidth * HERO_ASPECT)
    return (
      <View accessibilityLabel={a11y} accessibilityRole="image" accessible style={styles.hero}>
        <View onLayout={onLayout} style={[styles.heroSheet, { height: heroHeight || undefined }]}>
          {heroWidth > 0 ? (
            <IceSheet animate={animate} height={heroHeight} seed={seed} thickness={t} width={heroWidth} />
          ) : null}
        </View>
        <View style={styles.heroCaption}>
          <Text style={[styles.heroNumber, value === null && styles.mutedText]}>
            {value ?? '--'}
            <Text style={styles.heroScale}>/100</Text>
          </Text>
          <Text style={[styles.heroLabel, { color: labelColor }]}>{label}</Text>
        </View>
      </View>
    )
  }

  return (
    <View accessibilityLabel={a11y} accessibilityRole="image" accessible style={styles.row}>
      <IceSheet animate={animate} compact height={ROW_HEIGHT} seed={seed} thickness={t} width={ROW_WIDTH} />
      <Text numberOfLines={1} style={styles.rowText}>
        <Text style={[styles.rowLabel, { color: labelColor }]}>{label}</Text>
        {value === null ? null : <Text style={styles.rowNumber}>{` · ${value}`}</Text>}
      </Text>
    </View>
  )
}

const styles = StyleSheet.create({
  row: {
    alignItems: 'center',
    flexDirection: 'row',
    gap: 10,
  },
  rowText: {
    fontSize: 12,
  },
  rowLabel: {
    fontFamily: 'monospace',
    fontSize: 11,
    fontWeight: '700',
    letterSpacing: 1,
    textTransform: 'uppercase',
  },
  rowNumber: {
    color: ice.ink,
    fontFamily: 'monospace',
    fontSize: 12,
    fontVariant: ['tabular-nums'],
    fontWeight: '700',
  },
  hero: {
    alignSelf: 'stretch',
    gap: 12,
  },
  heroSheet: {
    alignSelf: 'stretch',
    minHeight: 1,
  },
  heroCaption: {
    alignItems: 'baseline',
    flexDirection: 'row',
    gap: 10,
  },
  heroNumber: {
    color: ice.ink,
    fontFamily: 'monospace',
    fontSize: 56,
    fontVariant: ['tabular-nums'],
    fontWeight: '900',
    letterSpacing: -2,
    lineHeight: 60,
  },
  heroLabel: {
    fontFamily: 'monospace',
    fontSize: 15,
    fontWeight: '700',
    letterSpacing: 1.5,
    textTransform: 'uppercase',
  },
  heroScale: {
    color: ice.muted,
    fontSize: 16,
    fontWeight: '700',
    letterSpacing: 0,
  },
  mutedText: {
    color: ice.muted,
  },
})

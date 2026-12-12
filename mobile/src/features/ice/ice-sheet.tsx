import { useEffect, useId, useMemo, useState } from 'react'
import Animated, {
  Easing,
  type SharedValue,
  useAnimatedProps,
  useReducedMotion,
  useSharedValue,
  withDelay,
  withTiming,
} from 'react-native-reanimated'
import Svg, { ClipPath, Defs, G, Path, type PathProps } from 'react-native-svg'

import { ice } from './ice-palette'
import {
  clampThickness,
  type CrackPath,
  crackPaths,
  crackVisible,
  ICE_BANDS,
  iceState,
  sheetOutline,
  surfaceStreaks,
} from './ice-state'

const AnimatedPath = Animated.createAnimatedComponent(Path)

/** Total time for cracks to spread after thickness drops. */
const SPREAD_MS = 2000
/** Short reveal on first mount. */
const MOUNT_MS = 400
/** Cracks retract quickly when thickness recovers. */
const HEAL_MS = 300

// Primitive copies so worklets capture plain strings and numbers.
const ALARM = ice.alarm
const INK = ice.ink
const MUTED = ice.muted
const EDGE = ice.iceEdge
const BAND_HAIRLINE = ICE_BANDS.hairline
const BAND_CRACKING = ICE_BANDS.cracking

function damageFrom(thickness: number): number {
  'worklet'
  return Math.min(1, Math.max(0, 1 - thickness / 100))
}

function crackColor(thickness: number): string {
  'worklet'
  if (thickness < BAND_CRACKING) return ALARM
  if (thickness < BAND_HAIRLINE) return INK
  return MUTED
}

function edgeColor(thickness: number): string {
  'worklet'
  if (thickness < BAND_CRACKING) return INK
  if (thickness < BAND_HAIRLINE) return MUTED
  return EDGE
}

type CrackAnim = { target: 0 | 1; delay: number; duration: number }

type Transition = { from: number | null; to: number | null; kind: 'mount' | 'change' }

/** Per-crack animation plan for a transition between two thickness values. */
function planCracks(cracks: CrackPath[], transition: Transition): CrackAnim[] {
  const before = cracks.map((c) => transition.kind === 'change' && crackVisible(c, transition.from))
  const after = cracks.map((c) => crackVisible(c, transition.to))
  const appearing = cracks.map((_, i) => i).filter((i) => !before[i] && after[i])
  const vanishing = cracks.map((_, i) => i).filter((i) => before[i] && !after[i])
  const plan: CrackAnim[] = cracks.map((_, i) =>
    after[i] ? { target: 1, delay: 0, duration: 250 } : { target: 0, delay: 0, duration: 150 },
  )

  const k = appearing.length
  if (k > 0) {
    // Cracks draw in depth order: each grows along its length, later ones start later.
    const total = transition.kind === 'mount' ? MOUNT_MS : SPREAD_MS
    const each = transition.kind === 'mount' ? 260 : Math.min(1400, Math.max(450, (total * 2.2) / k))
    const span = Math.max(0, total - each)
    appearing.forEach((idx, j) => {
      plan[idx] = { target: 1, delay: k === 1 ? 0 : Math.round((span * j) / (k - 1)), duration: Math.round(each) }
    })
  }
  const v = vanishing.length
  vanishing.forEach((idx, j) => {
    // Deepest cracks retract first.
    plan[idx] = { target: 0, delay: v === 1 ? 0 : Math.round((120 * (v - 1 - j)) / (v - 1)), duration: HEAL_MS - 60 }
  })
  return plan
}

function Crack({
  anim,
  crack,
  halo,
  instant,
  shownThickness,
  unit,
}: {
  anim: CrackAnim
  crack: CrackPath
  halo: boolean
  instant: boolean
  shownThickness: SharedValue<number>
  unit: number
}) {
  const progress = useSharedValue<number>(instant ? anim.target : 0)
  const length = crack.length
  const weight = crack.weight
  // Gap longer than the path so a hidden crack has nothing (not even a cap) on screen.
  const pad = 4
  const dashArray = [length, length + pad * 2]

  useEffect(() => {
    if (instant) {
      progress.set(anim.target)
      return
    }
    const easing = anim.target === 1 ? Easing.out(Easing.quad) : Easing.in(Easing.quad)
    progress.set(withDelay(anim.delay, withTiming(anim.target, { duration: anim.duration, easing })))
  }, [anim.target, anim.delay, anim.duration, instant, progress])

  const lineProps = useAnimatedProps<PathProps>(() => {
    const p = progress.get()
    const t = shownThickness.get()
    return {
      strokeDashoffset: (length + pad) * (1 - p),
      strokeOpacity: p > 0.001 ? 1 : 0,
      stroke: crackColor(t),
      strokeWidth: unit * weight * (0.4 + damageFrom(t) * 1.2),
    }
  })

  const haloProps = useAnimatedProps<PathProps>(() => {
    const p = progress.get()
    const t = shownThickness.get()
    return {
      strokeDashoffset: (length + pad) * (1 - p),
      strokeOpacity: p > 0.001 ? 0.6 : 0,
      strokeWidth: unit * weight * (0.4 + damageFrom(t) * 1.2) + unit * 1.6,
    }
  })

  return (
    <G>
      {halo ? (
        <AnimatedPath
          animatedProps={haloProps}
          d={crack.d}
          fill="none"
          stroke={ice.surface}
          strokeDasharray={dashArray}
          strokeLinecap="butt"
          strokeLinejoin="round"
        />
      ) : null}
      <AnimatedPath
        animatedProps={lineProps}
        d={crack.d}
        fill="none"
        strokeDasharray={dashArray}
        strokeLinecap="butt"
        strokeLinejoin="round"
      />
    </G>
  )
}

export function IceSheet({
  thickness,
  seed,
  width,
  height,
  animate = true,
  compact = false,
}: {
  thickness: number | null
  seed: string
  width: number
  height: number
  animate?: boolean
  compact?: boolean
}) {
  const reducedMotion = useReducedMotion()
  const instant = !animate || reducedMotion
  const t = clampThickness(thickness)
  const state = iceState(t)

  // Track transitions between thickness values (adjusting state during render, per React docs).
  const [transition, setTransition] = useState<Transition>({ from: t, to: t, kind: 'mount' })
  if (transition.to !== t) {
    setTransition({ from: transition.to, to: t, kind: 'change' })
  }

  const rawId = useId()
  const clipId = `ice-clip-${rawId.replace(/[^a-zA-Z0-9_-]/g, '')}`
  const inset = compact ? 2 : 3
  const outline = useMemo(
    () => sheetOutline(seed, width, height, { inset, compact }),
    [seed, width, height, inset, compact],
  )
  const streaks = useMemo(() => surfaceStreaks(seed, width, height, compact ? 1 : 4), [seed, width, height, compact])
  const cracks = useMemo(() => crackPaths(seed, width, height, { compact }), [seed, width, height, compact])
  const plan = useMemo(() => planCracks(cracks, transition), [cracks, transition])
  const geometryKey = `${seed}:${width}x${height}:${compact ? 'c' : 'f'}`

  const minDim = Math.min(width, height)
  const unit = compact ? 1.1 : Math.max(1, minDim / 110)
  const edgeBase = compact ? 1.1 : 1.5

  // Thickness as currently shown: drives crack colour, crack width and edge darkening so they
  // change in step with the spreading cracks rather than snapping.
  const shownThickness = useSharedValue<number>(t ?? 100)
  useEffect(() => {
    if (t === null) return
    if (instant) {
      shownThickness.set(t)
      return
    }
    const dropping = t < shownThickness.get()
    shownThickness.set(
      withTiming(t, {
        duration: dropping ? SPREAD_MS : HEAL_MS,
        easing: dropping ? Easing.inOut(Easing.quad) : Easing.out(Easing.quad),
      }),
    )
  }, [t, instant, shownThickness])

  const edgeProps = useAnimatedProps<PathProps>(() => {
    const st = shownThickness.get()
    return {
      stroke: edgeColor(st),
      strokeWidth: edgeBase * (1 + damageFrom(st) * 1.2),
      strokeOpacity: st < BAND_CRACKING ? 0.85 : 1,
    }
  })

  if (!(width > 0) || !(height > 0) || outline === '') {
    return <Svg height={Math.max(0, height)} width={Math.max(0, width)} />
  }

  const unknown = state === 'unknown'

  return (
    <Svg height={height} viewBox={`0 0 ${width} ${height}`} width={width}>
      <Defs>
        <ClipPath id={clipId}>
          <Path d={outline} />
        </ClipPath>
      </Defs>
      {unknown ? (
        <Path
          d={outline}
          fill={ice.iceFill}
          fillOpacity={0.45}
          stroke={ice.muted}
          strokeDasharray={compact ? [3, 3] : [6, 5]}
          strokeLinecap="round"
          strokeWidth={compact ? 1 : 1.25}
        />
      ) : (
        <Path d={outline} fill={ice.iceFill} />
      )}
      {unknown ? null : (
        <G clipPath={`url(#${clipId})`}>
          {streaks.map((d, i) => (
            <Path
              d={d}
              fill="none"
              key={`streak-${i}`}
              stroke={ice.surface}
              strokeLinecap="round"
              strokeOpacity={0.7}
              strokeWidth={compact ? 0.8 : 1}
            />
          ))}
          {cracks.map((crack, i) => (
            <Crack
              anim={plan[i]}
              crack={crack}
              halo={!compact}
              instant={instant}
              key={`${geometryKey}-${i}`}
              shownThickness={shownThickness}
              unit={unit}
            />
          ))}
        </G>
      )}
      {unknown ? null : <AnimatedPath animatedProps={edgeProps} d={outline} fill="none" strokeLinejoin="round" />}
    </Svg>
  )
}

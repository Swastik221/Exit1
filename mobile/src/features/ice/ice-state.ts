// Pure ice-sheet helpers. No React Native imports and no path aliases: this module is
// imported directly by node:test with type stripping.

export type IceState = 'solid' | 'hairline' | 'cracking' | 'breaking' | 'unknown'
export type IceStateLabel = 'Solid' | 'Hairline' | 'Cracking' | 'Breaking' | 'No data'

/** Lower bound (inclusive) of each band, in thickness units (0-100). */
export const ICE_BANDS = { solid: 70, hairline: 40, cracking: 15 } as const

/** Clamps to 0..100. Returns null for null/undefined/NaN/Infinity. */
export function clampThickness(thickness: number | null | undefined): number | null {
  if (thickness === null || thickness === undefined || !Number.isFinite(thickness)) {
    return null
  }
  return Math.min(100, Math.max(0, thickness))
}

/** Bands: 70-100 solid, 40-70 hairline, 15-40 cracking, 0-15 breaking (lower bound inclusive). */
export function iceState(thickness: number | null): IceState {
  const t = clampThickness(thickness)
  if (t === null) return 'unknown'
  if (t >= ICE_BANDS.solid) return 'solid'
  if (t >= ICE_BANDS.hairline) return 'hairline'
  if (t >= ICE_BANDS.cracking) return 'cracking'
  return 'breaking'
}

const LABELS: Record<IceState, IceStateLabel> = {
  solid: 'Solid',
  hairline: 'Hairline',
  cracking: 'Cracking',
  breaking: 'Breaking',
  unknown: 'No data',
}

export function iceStateLabel(state: IceState): IceStateLabel {
  return LABELS[state]
}

/** Damage = 1 - thickness / 100, in 0..1. Unknown thickness counts as no damage. */
export function damageOf(thickness: number | null): number {
  const t = clampThickness(thickness)
  return t === null ? 0 : 1 - t / 100
}

// ---------------------------------------------------------------------------
// Seeded randomness
// ---------------------------------------------------------------------------

/** FNV-1a 32-bit string hash. */
export function hashString(input: string): number {
  let h = 0x811c9dc5
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i)
    h = Math.imul(h, 0x01000193)
  }
  return h >>> 0
}

/** mulberry32 PRNG: deterministic floats in [0, 1). */
export function mulberry32(seed: number): () => number {
  let s = seed >>> 0
  return () => {
    s = (s + 0x6d2b79f5) >>> 0
    let t = s
    t = Math.imul(t ^ (t >>> 15), t | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

// ---------------------------------------------------------------------------
// Geometry
// ---------------------------------------------------------------------------

export type Point = { x: number; y: number }

export type CrackPath = {
  /** SVG path data (M/L polyline). */
  d: string
  /** Approximate path length in px (sum of segment lengths). */
  length: number
  /** Damage level (0..1) at which this crack appears: visible when damage >= depth. */
  depth: number
  /** Relative stroke weight: 1 = main fracture, lower = finer branch. */
  weight: number
}

export type CrackOptions = {
  /** Fewer, simpler cracks for small list-row sheets. */
  compact?: boolean
}

type Piece = { pts: Point[]; weight: number }

const TAU = Math.PI * 2

// Depth ranges per band. Each starts just above the band edge so that, e.g., thickness 70
// (solid) shows nothing and thickness 69 shows the first hairline crack.
const HAIRLINE_DEPTH: [number, number] = [0.301, 0.45]
const CRACKING_DEPTH: [number, number] = [0.601, 0.84]
const BREAKING_DEPTH: [number, number] = [0.851, 0.985]

const round1 = (n: number) => Math.round(n * 10) / 10

function dist(a: Point, b: Point): number {
  return Math.hypot(b.x - a.x, b.y - a.y)
}

function polylineLength(pts: Point[]): number {
  let total = 0
  for (let i = 1; i < pts.length; i++) total += dist(pts[i - 1], pts[i])
  return total
}

function toPathData(pts: Point[]): string {
  return pts.map((p, i) => `${i === 0 ? 'M' : 'L'}${round1(p.x)} ${round1(p.y)}`).join(' ')
}

function clampPoint(p: Point, w: number, h: number): Point {
  return { x: Math.min(w, Math.max(0, p.x)), y: Math.min(h, Math.max(0, p.y)) }
}

/** Point where segment a->b (a inside the box, b outside) leaves [0,w]x[0,h]. */
function exitPoint(a: Point, b: Point, w: number, h: number): Point {
  const dx = b.x - a.x
  const dy = b.y - a.y
  let t = 1
  if (b.x < 0) t = Math.min(t, -a.x / dx)
  if (b.x > w) t = Math.min(t, (w - a.x) / dx)
  if (b.y < 0) t = Math.min(t, -a.y / dy)
  if (b.y > h) t = Math.min(t, (h - a.y) / dy)
  t = Math.max(0, t)
  return clampPoint({ x: a.x + dx * t, y: a.y + dy * t }, w, h)
}

/**
 * Jagged walk from `start` heading roughly along `angle`. Stops after `maxLength` px or
 * when it hits the box edge (the last point is placed exactly on the edge).
 */
function walk(
  rng: () => number,
  start: Point,
  angle: number,
  step: number,
  jitter: number,
  maxLength: number,
  w: number,
  h: number,
): Point[] {
  const pts: Point[] = [start]
  let pos = start
  let travelled = 0
  let drift = 0
  for (let i = 0; i < 400 && travelled < maxLength; i++) {
    drift = drift * 0.55 + (rng() - 0.5) * 2 * jitter
    const a = angle + drift
    const len = Math.min(step * (0.6 + rng() * 0.8), maxLength - travelled + 0.01)
    const next = { x: pos.x + Math.cos(a) * len, y: pos.y + Math.sin(a) * len }
    if (next.x < 0 || next.x > w || next.y < 0 || next.y > h) {
      pts.push(exitPoint(pos, next, w, h))
      break
    }
    pts.push(next)
    travelled += len
    pos = next
  }
  return pts
}

/** Splits a polyline at vertices nearest to the given length fractions. Pieces share joints. */
function splitAt(pts: Point[], fractions: number[]): Point[][] {
  const cum = [0]
  for (let i = 1; i < pts.length; i++) cum.push(cum[i - 1] + dist(pts[i - 1], pts[i]))
  const total = cum[cum.length - 1]
  const cuts: number[] = []
  let prev = 0
  for (const f of fractions) {
    let idx = cum.findIndex((c) => c >= f * total)
    if (idx <= prev) idx = prev + 1
    if (idx >= pts.length - 1) break
    cuts.push(idx)
    prev = idx
  }
  const pieces: Point[][] = []
  let s = 0
  for (const c of cuts) {
    pieces.push(pts.slice(s, c + 1))
    s = c
  }
  pieces.push(pts.slice(s))
  return pieces
}

/** Normalised (elliptical) coordinates around a centre so rings follow the sheet's aspect. */
function toNorm(p: Point, c: Point, w: number, h: number): { r: number; a: number } {
  const nx = (p.x - c.x) / (w / 2)
  const ny = (p.y - c.y) / (h / 2)
  return { r: Math.hypot(nx, ny), a: Math.atan2(ny, nx) }
}

function nearestAtRadius(ray: Point[], c: Point, rho: number, w: number, h: number): Point | null {
  let best: Point | null = null
  let bestErr = Infinity
  for (let i = 1; i < ray.length; i++) {
    const err = Math.abs(toNorm(ray[i], c, w, h).r - rho)
    if (err < bestErr) {
      bestErr = err
      best = ray[i]
    }
  }
  return best && bestErr < rho * 0.4 ? best : null
}

/** Concentric "ring" fracture between two radial cracks: this is what fragments the sheet. */
function ringSegment(rng: () => number, c: Point, from: Point, to: Point, rho: number, w: number, h: number): Point[] {
  const a0 = toNorm(from, c, w, h).a
  const a1 = toNorm(to, c, w, h).a
  let delta = a1 - a0
  while (delta > Math.PI) delta -= TAU
  while (delta < -Math.PI) delta += TAU
  const n = 3 + Math.floor(rng() * 2)
  const pts: Point[] = [from]
  for (let k = 1; k < n; k++) {
    const a = a0 + (delta * k) / n
    const r = rho * (0.86 + rng() * 0.28)
    pts.push(clampPoint({ x: c.x + Math.cos(a) * r * (w / 2), y: c.y + Math.sin(a) * r * (h / 2) }, w, h))
  }
  pts.push(to)
  return pts
}

function localAngle(pts: Point[], i: number): number {
  const a = pts[Math.max(0, i - 1)]
  const b = pts[Math.min(pts.length - 1, i + 1)]
  return Math.atan2(b.y - a.y, b.x - a.x)
}

function branch(
  rng: () => number,
  ray: Point[],
  fromFrac: number,
  toFrac: number,
  step: number,
  maxLength: number,
  w: number,
  h: number,
): Point[] | null {
  const n = ray.length
  if (n < 3) return null
  const lo = Math.max(1, Math.floor((n - 1) * fromFrac))
  const hi = Math.max(lo, Math.min(n - 2, Math.floor((n - 1) * toFrac)))
  const i = lo + Math.floor(rng() * (hi - lo + 1))
  const side = rng() < 0.5 ? -1 : 1
  const angle = localAngle(ray, i) + side * (0.45 + rng() * 0.55)
  return walk(rng, ray[i], angle, step, 0.42, maxLength, w, h)
}

function assignDepths(pieces: Piece[], [lo, hi]: [number, number]): (Piece & { depth: number })[] {
  return pieces.map((p, i) => ({
    ...p,
    depth: pieces.length === 1 ? lo : lo + ((hi - lo) * i) / (pieces.length - 1),
  }))
}

/**
 * Deterministic ice-fracture geometry for a token. Same seed and size always produce the same
 * cracks. The result is ordered by `depth` (ascending): low damage reveals one or two fine
 * cracks from the impact point, mid damage spreads radial fractures and inner ring cracks,
 * high damage extends fractures to the edges, adds outer rings, a second impact and fine
 * branches (fragmented look).
 */
export function crackPaths(seed: string, width: number, height: number, options: CrackOptions = {}): CrackPath[] {
  const w = width
  const h = height
  if (!(w > 0) || !(h > 0) || !Number.isFinite(w) || !Number.isFinite(h)) return []
  const compact = options.compact === true
  const rng = mulberry32(hashString(seed))
  const minDim = Math.min(w, h)
  const step = Math.max(2.5, minDim * (compact ? 0.13 : 0.075))
  const jitter = compact ? 0.3 : 0.38

  // Primary impact point, away from the edges.
  const impact: Point = { x: w * (0.3 + rng() * 0.4), y: h * (0.3 + rng() * 0.4) }
  const rayCount = compact ? 4 : 5 + Math.floor(rng() * 3)
  const base = rng() * TAU
  const gap = TAU / rayCount
  const rays: Point[][] = []
  for (let i = 0; i < rayCount; i++) {
    const angle = base + i * gap + (rng() - 0.5) * gap * 0.5
    rays.push(walk(rng, impact, angle, step, jitter, Infinity, w, h))
  }

  // Reveal order: ray 0 and its roughly-opposite ray first (one fine crack through the impact).
  const half = Math.floor(rayCount / 2)
  const order = [0, half, ...rays.map((_, i) => i).filter((i) => i !== 0 && i !== half)]
  const fractions = compact ? [0.42 + rng() * 0.12] : [0.38 + rng() * 0.1, 0.68 + rng() * 0.1]
  const staged = rays.map((r) => splitAt(r, fractions))
  const lastStage = (i: number) => staged[i].length - 1

  const hairline: Piece[] = []
  const cracking: Piece[] = []
  const breaking: Piece[] = []

  // Hairline: the first stage of two opposite rays.
  for (const i of order.slice(0, 2)) hairline.push({ pts: staged[i][0], weight: 1 })

  // Cracking: remaining first stages, then middle stages, inner ring, a few branches.
  for (const i of order.slice(2)) cracking.push({ pts: staged[i][0], weight: 1 })
  for (const i of order) {
    for (let s = 1; s < lastStage(i); s++) cracking.push({ pts: staged[i][s], weight: 0.95 })
  }
  const ringPieces = (rho: number, weight: number, into: Piece[]) => {
    for (let k = 0; k < rayCount; k++) {
      const a = nearestAtRadius(rays[k], impact, rho, w, h)
      const b = nearestAtRadius(rays[(k + 1) % rayCount], impact, rho, w, h)
      if (a && b) into.push({ pts: ringSegment(rng, impact, a, b, rho, w, h), weight })
    }
  }
  if (!compact) {
    ringPieces(0.3, 0.6, cracking)
    for (let k = 0; k < 2; k++) {
      const micro = walk(rng, impact, rng() * TAU, step * 0.5, 0.5, minDim * (0.06 + rng() * 0.08), w, h)
      cracking.push({ pts: micro, weight: 0.4 })
    }
  }
  const crackingBranches = compact ? 1 : 3
  for (let k = 0; k < crackingBranches; k++) {
    const b = branch(rng, rays[order[k % rayCount]], 0.2, 0.55, step * 0.75, minDim * (0.14 + rng() * 0.14), w, h)
    if (b) cracking.push({ pts: b, weight: 0.55 })
  }

  // Breaking: fractures reach the edges, outer rings, second impact, branches, fine spidering.
  for (const i of order) {
    if (lastStage(i) > 0) breaking.push({ pts: staged[i][lastStage(i)], weight: 1 })
  }
  ringPieces(compact ? 0.45 : 0.6, compact ? 0.75 : 0.6, breaking)
  if (!compact) {
    const second: Point = {
      x: w * (impact.x < w / 2 ? 0.66 + rng() * 0.18 : 0.16 + rng() * 0.18),
      y: h * (0.25 + rng() * 0.5),
    }
    const base2 = rng() * TAU
    const secondRays = [0, 1, 2].map((i) =>
      splitAt(walk(rng, second, base2 + (i * TAU) / 3 + (rng() - 0.5) * 0.6, step, jitter, Infinity, w, h), [0.5]),
    )
    for (const r of secondRays) breaking.push({ pts: r[0], weight: 0.85 })
    for (const r of secondRays) if (r.length > 1) breaking.push({ pts: r[1], weight: 0.85 })
  }
  const breakingBranches = compact ? 1 : 4
  for (let k = 0; k < breakingBranches; k++) {
    const ray = rays[order[(k + 1) % rayCount]]
    const reach = k % 2 === 0 ? Infinity : minDim * (0.18 + rng() * 0.16)
    const b = branch(rng, ray, 0.5, 0.9, step * 0.75, reach, w, h)
    if (b) breaking.push({ pts: b, weight: 0.5 })
  }
  if (!compact) {
    for (let k = 0; k < 3; k++) {
      const micro = walk(rng, impact, rng() * TAU, step * 0.45, 0.55, minDim * (0.05 + rng() * 0.07), w, h)
      breaking.push({ pts: micro, weight: 0.35 })
    }
  }

  const keep = (p: Piece) => p.pts.length >= 2 && polylineLength(p.pts) > 0.5
  return [
    ...assignDepths(hairline.filter(keep), HAIRLINE_DEPTH),
    ...assignDepths(cracking.filter(keep), CRACKING_DEPTH),
    ...assignDepths(breaking.filter(keep), BREAKING_DEPTH),
  ].map((p) => ({
    d: toPathData(p.pts),
    length: round1(polylineLength(p.pts)),
    depth: Math.round(p.depth * 10000) / 10000,
    weight: p.weight,
  }))
}

/** True when a crack should be drawn at this thickness (unknown thickness draws no cracks). */
export function crackVisible(crack: Pick<CrackPath, 'depth'>, thickness: number | null): boolean {
  if (clampThickness(thickness) === null) return false
  return damageOf(thickness) >= crack.depth
}

/**
 * Slightly irregular rounded outline for the sheet, inset from the box so the stroke is not
 * clipped. Edge jitter only moves inward.
 */
export function sheetOutline(
  seed: string,
  width: number,
  height: number,
  options: { inset?: number; compact?: boolean } = {},
): string {
  const inset = options.inset ?? 2
  const compact = options.compact === true
  const x0 = inset
  const y0 = inset
  const x1 = width - inset
  const y1 = height - inset
  const bw = x1 - x0
  const bh = y1 - y0
  if (!(bw > 0) || !(bh > 0)) return ''
  const rng = mulberry32(hashString(`${seed}#outline`))
  const minDim = Math.min(bw, bh)
  const r = minDim * (compact ? 0.2 : 0.12)
  const jag = minDim * (compact ? 0.015 : 0.022)
  const perSide = compact ? 1 : 3
  const f = (n: number) => round1(n)

  // Each side: start, end and inward normal. Corners are joined with quadratic curves.
  const sides: { from: Point; to: Point; normal: Point; corner: Point }[] = [
    { from: { x: x0 + r, y: y0 }, to: { x: x1 - r, y: y0 }, normal: { x: 0, y: 1 }, corner: { x: x1, y: y0 } },
    { from: { x: x1, y: y0 + r }, to: { x: x1, y: y1 - r }, normal: { x: -1, y: 0 }, corner: { x: x1, y: y1 } },
    { from: { x: x1 - r, y: y1 }, to: { x: x0 + r, y: y1 }, normal: { x: 0, y: -1 }, corner: { x: x0, y: y1 } },
    { from: { x: x0, y: y1 - r }, to: { x: x0, y: y0 + r }, normal: { x: 1, y: 0 }, corner: { x: x0, y: y0 } },
  ]
  const parts: string[] = [`M${f(sides[0].from.x)} ${f(sides[0].from.y)}`]
  sides.forEach((side, i) => {
    for (let k = 1; k <= perSide; k++) {
      const t = (k + (rng() - 0.5) * 0.6) / (perSide + 1)
      const off = rng() * jag
      const x = side.from.x + (side.to.x - side.from.x) * t + side.normal.x * off
      const y = side.from.y + (side.to.y - side.from.y) * t + side.normal.y * off
      parts.push(`L${f(x)} ${f(y)}`)
    }
    parts.push(`L${f(side.to.x)} ${f(side.to.y)}`)
    const next = sides[(i + 1) % sides.length].from
    const pull = rng() * jag
    const cx = side.corner.x + (side.corner.x === x0 ? pull : -pull)
    const cy = side.corner.y + (side.corner.y === y0 ? pull : -pull)
    parts.push(`Q${f(cx)} ${f(cy)} ${f(next.x)} ${f(next.y)}`)
  })
  parts.push('Z')
  return parts.join(' ')
}

/** Faint, consistently slanted glints on the ice surface (decorative texture). */
export function surfaceStreaks(seed: string, width: number, height: number, count: number): string[] {
  if (!(width > 0) || !(height > 0) || count <= 0) return []
  const rng = mulberry32(hashString(`${seed}#streaks`))
  const out: string[] = []
  for (let i = 0; i < count; i++) {
    const start = { x: width * (0.1 + rng() * 0.7), y: height * (0.18 + rng() * 0.64) }
    const angle = -0.38 + (rng() - 0.5) * 0.2
    const len = width * (0.07 + rng() * 0.14)
    const mid = {
      x: start.x + Math.cos(angle) * len * 0.55,
      y: start.y + Math.sin(angle) * len * 0.55 + (rng() - 0.5) * 1.5,
    }
    const end = { x: start.x + Math.cos(angle) * len, y: start.y + Math.sin(angle) * len }
    out.push(toPathData([start, mid, end].map((p) => clampPoint(p, width, height))))
  }
  return out
}

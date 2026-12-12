import assert from 'node:assert/strict'
import { test } from 'node:test'

import { crackPaths, crackVisible, damageOf, iceState, iceStateLabel, sheetOutline } from './ice-state.ts'

const visibleCount = (seed: string, thickness: number, compact = false) =>
  crackPaths(seed, 360, 160, { compact }).filter((c) => crackVisible(c, thickness)).length

const pathPoints = (d: string) => {
  const nums = (d.match(/-?\d+(\.\d+)?/g) ?? []).map(Number)
  const pts: { x: number; y: number }[] = []
  for (let i = 0; i + 1 < nums.length; i += 2) pts.push({ x: nums[i], y: nums[i + 1] })
  return pts
}

test('iceState band edges', () => {
  assert.equal(iceState(100), 'solid')
  assert.equal(iceState(70), 'solid')
  assert.equal(iceState(69.99), 'hairline')
  assert.equal(iceState(40), 'hairline')
  assert.equal(iceState(39.99), 'cracking')
  assert.equal(iceState(15), 'cracking')
  assert.equal(iceState(14.99), 'breaking')
  assert.equal(iceState(0), 'breaking')
})

test('iceState handles missing and out-of-range input', () => {
  assert.equal(iceState(null), 'unknown')
  assert.equal(iceState(Number.NaN), 'unknown')
  assert.equal(iceState(Number.POSITIVE_INFINITY), 'unknown')
  assert.equal(iceState(140), 'solid')
  assert.equal(iceState(-5), 'breaking')
})

test('iceStateLabel', () => {
  assert.equal(iceStateLabel('solid'), 'Solid')
  assert.equal(iceStateLabel('hairline'), 'Hairline')
  assert.equal(iceStateLabel('cracking'), 'Cracking')
  assert.equal(iceStateLabel('breaking'), 'Breaking')
  assert.equal(iceStateLabel('unknown'), 'No data')
})

test('damageOf', () => {
  assert.equal(damageOf(100), 0)
  assert.equal(damageOf(0), 1)
  assert.equal(damageOf(null), 0)
  assert.ok(Math.abs(damageOf(25) - 0.75) < 1e-9)
})

test('crackPaths is deterministic per seed', () => {
  const a = crackPaths('So11111111111111111111111111111111111111112', 360, 160)
  const b = crackPaths('So11111111111111111111111111111111111111112', 360, 160)
  assert.deepEqual(a, b)
  const other = crackPaths('EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v', 360, 160)
  assert.notDeepEqual(a, other)
  assert.equal(sheetOutline('mint', 200, 90), sheetOutline('mint', 200, 90))
})

test('crackPaths is ordered by depth with sane geometry', () => {
  for (const seed of ['a', 'mint-1', 'mint-2', 'xyz', 'So1111']) {
    for (const compact of [false, true]) {
      const [w, h] = compact ? [64, 40] : [360, 160]
      const cracks = crackPaths(seed, w, h, { compact })
      assert.ok(cracks.length > 0)
      for (let i = 0; i < cracks.length; i++) {
        const c = cracks[i]
        assert.ok(c.d.startsWith('M'))
        assert.ok(c.length > 0)
        assert.ok(c.depth > 0.3 && c.depth < 1)
        if (i > 0) assert.ok(c.depth >= cracks[i - 1].depth)
        for (const p of pathPoints(c.d)) {
          assert.ok(p.x >= -0.1 && p.x <= w + 0.1 && p.y >= -0.1 && p.y <= h + 0.1, `${seed} point out of box`)
        }
      }
    }
  }
})

test('more damage reveals more cracks', () => {
  for (const seed of ['a', 'mint-1', 'mint-2', 'xyz']) {
    let prev = 0
    for (let t = 100; t >= 0; t--) {
      const n = visibleCount(seed, t)
      assert.ok(n >= prev, `${seed}: count dropped at thickness ${t}`)
      prev = n
    }
    assert.equal(visibleCount(seed, 70), 0, 'solid shows no cracks')
    const hairline = visibleCount(seed, 50)
    assert.ok(hairline >= 1 && hairline <= 2, 'hairline shows one or two cracks')
    const cracking = visibleCount(seed, 25)
    const breaking = visibleCount(seed, 5)
    assert.ok(cracking > hairline)
    assert.ok(breaking > cracking)
    assert.equal(visibleCount(seed, 0), crackPaths(seed, 360, 160).length)
    assert.equal(visibleCount(seed, Number.NaN), 0)
  }
})

test('breaking cracks reach the edges and compact has fewer cracks', () => {
  const w = 360
  const h = 160
  const cracks = crackPaths('edge-check', w, h)
  const onEdge = cracks.filter((c) => {
    const pts = pathPoints(c.d)
    const last = pts[pts.length - 1]
    return last.x <= 0.1 || last.x >= w - 0.1 || last.y <= 0.1 || last.y >= h - 0.1
  })
  assert.ok(onEdge.length >= 4)
  assert.ok(onEdge.filter((c) => c.depth > 0.85).length >= 4, 'fractures reach the edges when breaking')
  assert.ok(
    onEdge.every((c) => c.depth > 0.6),
    'hairline cracks stay inside the sheet',
  )
  assert.ok(crackPaths('edge-check', 64, 40, { compact: true }).length < cracks.length)
})

test('crackPaths handles degenerate sizes', () => {
  assert.deepEqual(crackPaths('a', 0, 100), [])
  assert.deepEqual(crackPaths('a', Number.NaN, 100), [])
  assert.equal(sheetOutline('a', 2, 2, { inset: 2 }), '')
})

import assert from 'node:assert/strict'
import { test } from 'node:test'

import { exitLine, pct, positionThickness, usd } from './format.ts'

test('exit line follows the copy rules', () => {
  assert.equal(exitLine(6100, 4200), 'You can exit $4,200.00 of $6,100.00 under 2%.')
  assert.equal(exitLine(100, 500), 'Solid. You can exit all of it under 2%.')
  assert.equal(exitLine(null, 5), 'No market data for this token yet.')
})

test('thickness formula', () => {
  assert.equal(positionThickness(1000, 250), 25)
  assert.equal(positionThickness(1000, 5000), 100)
  assert.equal(positionThickness(null, 1), null)
})

test('formatting', () => {
  assert.equal(usd(1234567), '$1.23M')
  assert.equal(usd(0.001), '<$0.01')
  assert.equal(pct(3.14159), '3.1%')
  assert.equal(pct(21.4), '21%')
  assert.equal(pct(99.99), '100%')
})

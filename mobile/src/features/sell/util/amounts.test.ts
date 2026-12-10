import assert from 'node:assert/strict'
import { test } from 'node:test'

import { formatUnits, portionOfAmount } from './amounts.ts'

test('portionOfAmount rounds down and stays exact beyond 2^53', () => {
  assert.equal(portionOfAmount('1000', 25), '250')
  assert.equal(portionOfAmount('3', 50), '1')
  assert.equal(portionOfAmount('18446744073709551615', 100), '18446744073709551615')
  assert.equal(portionOfAmount('18446744073709551615', 50), '9223372036854775807')
})

test('portionOfAmount validates input', () => {
  assert.throws(() => portionOfAmount('1.5', 50))
  assert.throws(() => portionOfAmount('10', 0))
  assert.throws(() => portionOfAmount('10', 101))
})

test('formatUnits', () => {
  assert.equal(formatUnits('1500000', 6), '1.5')
  assert.equal(formatUnits('1000000', 6), '1')
  assert.equal(formatUnits('123456789012', 9), '123.456789')
  assert.equal(formatUnits('5', 0), '5')
  assert.equal(formatUnits('1', 9), '0')
})

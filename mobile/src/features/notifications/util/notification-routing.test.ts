import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { createResponseDeduper, parseRiskAlertPayload, routeForNotificationData } from './notification-routing.ts'

const MINT = '7ygzu2CAH73wKQPNhibwxcqps4uhkNjX559Tqn8MfU9x'

describe('routeForNotificationData', () => {
  test('routes a risk alert to the token detail screen with the alert id', () => {
    assert.deepEqual(routeForNotificationData({ type: 'risk_alert', mint: MINT, alertId: '42', level: 'critical' }), {
      pathname: '/token/[mint]',
      params: { mint: MINT, alertId: '42' },
    })
  })

  test('carries the thickness before the drop so the ice can crack on open', () => {
    assert.deepEqual(
      routeForNotificationData({
        type: 'risk_alert',
        mint: MINT,
        alertId: '42',
        watchId: '3',
        thicknessBefore: '100',
        thicknessAfter: '12',
        dropPct: '41.0',
      }),
      { pathname: '/token/[mint]', params: { mint: MINT, alertId: '42', from: '100' } },
    )
  })

  test('works without an alert id (FCM data values are strings; missing is fine)', () => {
    assert.deepEqual(routeForNotificationData({ type: 'risk_alert', mint: ` ${MINT} ` }), {
      pathname: '/token/[mint]',
      params: { mint: MINT },
    })
  })

  for (const [name, data] of [
    ['null', null],
    ['string', 'risk_alert'],
    ['wrong type', { type: 'marketing', mint: MINT }],
    ['missing mint', { type: 'risk_alert' }],
    ['invalid mint', { type: 'risk_alert', mint: 'not-a-mint' }],
    ['path traversal attempt', { type: 'risk_alert', mint: '../settings' }],
  ] as const) {
    test(`ignores ${name}`, () => assert.equal(routeForNotificationData(data), null))
  }
})

describe('parseRiskAlertPayload', () => {
  test('reads the spec data block and rejects out-of-range numbers', () => {
    const p = parseRiskAlertPayload({
      type: 'risk_alert',
      mint: MINT,
      alertId: '9',
      thicknessBefore: '80',
      thicknessAfter: '250',
      dropPct: 'abc',
    })
    assert.equal(p?.thicknessBefore, 80)
    assert.equal(p?.thicknessAfter, null)
    assert.equal(p?.dropPct, null)
  })

  test('drops non-positive / non-integer alert ids', () => {
    assert.equal(parseRiskAlertPayload({ type: 'risk_alert', mint: MINT, alertId: 'abc' })?.alertId, null)
    assert.equal(parseRiskAlertPayload({ type: 'risk_alert', mint: MINT, alertId: '-1' })?.alertId, null)
    assert.equal(parseRiskAlertPayload({ type: 'risk_alert', mint: MINT, alertId: 7 })?.alertId, 7)
  })
})

describe('createResponseDeduper', () => {
  test('lets each notification response through once (cold start + listener)', () => {
    const shouldHandle = createResponseDeduper()
    assert.equal(shouldHandle('n1'), true)
    assert.equal(shouldHandle('n1'), false)
    assert.equal(shouldHandle('n2'), true)
  })
})

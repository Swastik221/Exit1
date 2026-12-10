import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { normalizeWalletError, WalletError, withWalletTimeout } from './wallet-errors.ts'

describe('normalizeWalletError', () => {
  const cases: [string, unknown, 'connect' | 'sign', WalletError['code']][] = [
    ['seeker no wallet', { code: 'no-wallet-found', message: 'x' }, 'connect', 'unavailable'],
    ['seeker association timeout', { code: 'association-failed' }, 'connect', 'timeout'],
    ['seeker user cancel', { code: 'cancelled' }, 'connect', 'rejected'],
    ['seeker auth declined', { code: 'authorization-declined' }, 'connect', 'rejected'],
    ['seeker sign declined', { code: 'request-declined' }, 'sign', 'rejected'],
    ['seeker session closed', { code: 'session-closed' }, 'sign', 'session_lost'],
    ['seeker wallet error while signing', { code: 'wallet-error' }, 'sign', 'signing_failed'],
    ['mwa wallet not found', { code: 'ERROR_WALLET_NOT_FOUND' }, 'connect', 'unavailable'],
    ['mwa association cancelled', { code: 'ERROR_ASSOCIATION_CANCELLED' }, 'connect', 'rejected'],
    ['mwa session timeout', { code: 'ERROR_SESSION_TIMEOUT' }, 'connect', 'timeout'],
    ['mwa protocol NOT_SIGNED', { code: -3, message: 'not signed' }, 'sign', 'rejected'],
    ['mwa protocol AUTHORIZATION_FAILED', { code: -1 }, 'connect', 'rejected'],
    ['mwa invalid payloads', { code: -2 }, 'sign', 'signing_failed'],
    ['android cancellation text', new Error('java.util.concurrent.CancellationException'), 'connect', 'rejected'],
    ['plain timeout text', new Error('Request timed out'), 'connect', 'timeout'],
    ['unknown during sign', new Error('boom'), 'sign', 'signing_failed'],
    ['unknown during connect', 'weird', 'connect', 'unknown'],
  ]
  for (const [name, input, op, expected] of cases) {
    test(name, () => {
      const err = normalizeWalletError(input, op)
      assert.ok(err instanceof WalletError)
      assert.equal(err.code, expected)
      assert.equal(err.operation, op)
      assert.ok(err.message.length > 0)
    })
  }

  test('passes through an existing WalletError', () => {
    const original = new WalletError('not_connected', 'sign', 'x')
    assert.equal(normalizeWalletError(original, 'connect'), original)
  })
})

describe('withWalletTimeout', () => {
  test('resolves when the wallet answers in time', async () => {
    assert.equal(await withWalletTimeout(Promise.resolve('ok'), 50, 'connect'), 'ok')
  })

  test('rejects with a timeout WalletError when the wallet hangs', async () => {
    await assert.rejects(withWalletTimeout(new Promise(() => {}), 10, 'connect'), (err: unknown) => {
      return err instanceof WalletError && err.code === 'timeout' && err.operation === 'connect'
    })
  })

  test('propagates the original rejection', async () => {
    await assert.rejects(withWalletTimeout(Promise.reject(new Error('declined')), 50, 'sign'), /declined/)
  })
})

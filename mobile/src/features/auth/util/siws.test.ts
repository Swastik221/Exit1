import assert from 'node:assert/strict'
import { describe, test } from 'node:test'

import { extractMessageSignature, SignInMessageError, validateSignInMessage } from './siws.ts'

const ADDRESS = '9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM'
const now = new Date('2026-12-10T12:00:30Z')

function message(
  overrides: Partial<Record<'domain' | 'address' | 'uri' | 'nonce' | 'issued' | 'expires' | 'version', string>> = {},
) {
  const m = {
    domain: 'exit.example',
    address: ADDRESS,
    uri: 'https://exit.example',
    nonce: '0123456789abcdef0123456789abcdef',
    issued: '2026-12-10T12:00:00Z',
    expires: '2026-12-10T12:05:00Z',
    version: '1',
    ...overrides,
  }
  return `${m.domain} wants you to sign in with your Solana account:\n${m.address}\n\nSign in to EXIT.\n\nURI: ${m.uri}\nVersion: ${m.version}\nChain ID: mainnet\nNonce: ${m.nonce}\nIssued At: ${m.issued}\nExpiration Time: ${m.expires}`
}

const expected = { address: ADDRESS, domain: 'exit.example', uri: 'https://exit.example', now }

describe('validateSignInMessage', () => {
  test('accepts the server message for this wallet and domain', () => {
    const p = validateSignInMessage(message(), expected)
    assert.equal(p.nonce, '0123456789abcdef0123456789abcdef')
    assert.equal(p.chainId, 'mainnet')
  })

  const rejects: [string, string][] = [
    ['another domain (phishing)', message({ domain: 'evil.example' })],
    ['another wallet', message({ address: '4Nd1mBQtrMJVYVfKf2PJy9NZUZdTAsp7D4xWLs4gDB4T' })],
    ['another URI', message({ uri: 'https://evil.example' })],
    ['expired', message({ expires: '2026-12-10T12:00:00Z' })],
    ['too long lifetime', message({ expires: '2026-12-11T12:00:00Z' })],
    ['issued in the future', message({ issued: '2026-12-10T12:10:00Z', expires: '2026-12-10T12:12:00Z' })],
    ['bad nonce', message({ nonce: 'x' })],
    ['bad version', message({ version: '2' })],
    ['not SIWS', 'Please sign this to claim your airdrop'],
  ]
  for (const [name, msg] of rejects) {
    test(`rejects ${name}`, () => assert.throws(() => validateSignInMessage(msg, expected), SignInMessageError))
  }
})

describe('extractMessageSignature', () => {
  const msg = new TextEncoder().encode('hello')
  const sig = new Uint8Array(64).fill(7)

  test('bare 64-byte signature', () => assert.deepEqual(extractMessageSignature(msg, sig), sig))

  test('message || signature', () => {
    const signed = new Uint8Array([...msg, ...sig])
    assert.deepEqual(extractMessageSignature(msg, signed), sig)
  })

  test('rejects other shapes and a different message prefix', () => {
    assert.throws(() => extractMessageSignature(msg, new Uint8Array(10)), SignInMessageError)
    const wrongPrefix = new Uint8Array([...new TextEncoder().encode('jello'), ...sig])
    assert.throws(() => extractMessageSignature(msg, wrongPrefix), SignInMessageError)
  })
})

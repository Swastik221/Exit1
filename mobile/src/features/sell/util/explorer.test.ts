import assert from 'node:assert/strict'
import { test } from 'node:test'

import { explorerTxUrl } from './explorer.ts'

// A real-format signature (base58 of 64 bytes).
const SIG = '5VERv8NMvzbJMEkV8xnrLkEaWRtSz9CosKDYjCJjBRnbJLgp8uirBgmQpjKhoR4tjF3ZpRzrFmBV6UjKdiSZkQUW'

test('mainnet link uses the signature exactly', () => {
  assert.equal(explorerTxUrl(SIG), `https://solscan.io/tx/${SIG}`)
})

test('devnet link carries the cluster', () => {
  assert.equal(explorerTxUrl(SIG, 'devnet'), `https://solscan.io/tx/${SIG}?cluster=devnet`)
})

test('refuses anything that is not a transaction signature', () => {
  for (const bad of ['', 'abc', '9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM', `${SIG}?x=1`, '../../evil']) {
    assert.equal(explorerTxUrl(bad), null, bad)
  }
})

import assert from 'node:assert/strict'
import { before, describe, test } from 'node:test'

import {
  AccountRole,
  address,
  appendTransactionMessageInstruction,
  blockhash,
  compileTransaction,
  createTransactionMessage,
  generateKeyPairSigner,
  getBase64Decoder,
  getTransactionEncoder,
  type KeyPairSigner,
  partiallySignTransaction,
  pipe,
  setTransactionMessageFeePayer,
  setTransactionMessageLifetimeUsingBlockhash,
  setTransactionMessageLifetimeUsingDurableNonce,
  type Nonce,
} from '@solana/kit'

import { UnsafeTransactionError, verifyUnsignedExitTransaction } from './verify-unsigned-transaction.ts'

const MEMO = address('MemoSq4gqABAXKb96qnH8TysNcWxMyWCqXgDLGmfcHr')
const BLOCKHASH = { blockhash: blockhash('EkSnNWid2cvwEVnVx9aBqawnmiCNiDgp3gUdkDPTKN1N'), lastValidBlockHeight: 500n }

let wallet: KeyPairSigner
let attacker: KeyPairSigner

before(async () => {
  wallet = await generateKeyPairSigner()
  attacker = await generateKeyPairSigner()
})

const toBase64 = (bytes: Uint8Array | ReadonlyUint8Array) => getBase64Decoder().decode(bytes)
type ReadonlyUint8Array = Parameters<ReturnType<typeof getBase64Decoder>['decode']>[0]

function buildTx({
  version = 0,
  feePayer = wallet.address,
  extraSigner,
}: { version?: 0 | 'legacy'; feePayer?: string; extraSigner?: string } = {}) {
  const accounts = extraSigner ? [{ address: address(extraSigner), role: AccountRole.READONLY_SIGNER }] : []
  const message = pipe(
    createTransactionMessage({ version }),
    (m) => setTransactionMessageFeePayer(address(feePayer), m),
    (m) => setTransactionMessageLifetimeUsingBlockhash(BLOCKHASH, m),
    (m) => appendTransactionMessageInstruction({ programAddress: MEMO, accounts, data: new Uint8Array([1, 2, 3]) }, m),
  )
  return compileTransaction(message)
}

const encode = (tx: Parameters<ReturnType<typeof getTransactionEncoder>['encode']>[0]) =>
  toBase64(getTransactionEncoder().encode(tx))

function verify(
  transactionBase64: string,
  overrides: Partial<Parameters<typeof verifyUnsignedExitTransaction>[0]> = {},
) {
  return verifyUnsignedExitTransaction({
    transactionBase64,
    wallet: wallet.address,
    lastValidBlockHeight: 500n,
    currentBlockHeight: 450n,
    ...overrides,
  })
}

function assertRejected(fn: () => unknown, reason: UnsafeTransactionError['reason']) {
  assert.throws(fn, (err: unknown) => {
    assert.ok(err instanceof UnsafeTransactionError, `expected UnsafeTransactionError, got ${String(err)}`)
    assert.equal(err.reason, reason)
    return true
  })
}

describe('verifyUnsignedExitTransaction', () => {
  describe('accepts', () => {
    test('a v0 transaction where the wallet is fee payer and sole unsigned signer', () => {
      const result = verify(encode(buildTx()))
      assert.equal(result.feePayer, wallet.address)
      assert.equal(result.version, 0)
      assert.equal(result.instructionCount, 1)
      assert.equal(result.blocksRemaining, 50n)
    })

    test('a legacy transaction', () => {
      assert.equal(verify(encode(buildTx({ version: 'legacy' }))).version, 'legacy')
    })

    test('numeric block heights', () => {
      assert.equal(verify(encode(buildTx()), { lastValidBlockHeight: 10, currentBlockHeight: 9 }).blocksRemaining, 1n)
    })
  })

  describe('rejects malicious transactions', () => {
    test('fee payer is another account', () => {
      assertRejected(() => verify(encode(buildTx({ feePayer: attacker.address }))), 'wrong_fee_payer')
    })

    test('an additional required signer (user would co-sign for someone else)', () => {
      assertRejected(() => verify(encode(buildTx({ extraSigner: attacker.address }))), 'unexpected_signers')
    })

    test('signatures already attached', async () => {
      const signed = await partiallySignTransaction([wallet.keyPair], buildTx())
      assertRejected(() => verify(encode(signed)), 'already_signed')
    })

    test('durable nonce lifetime (never expires)', () => {
      const nonceAccount = attacker.address
      const message = pipe(
        createTransactionMessage({ version: 0 }),
        (m) => setTransactionMessageFeePayer(wallet.address, m),
        (m) =>
          setTransactionMessageLifetimeUsingDurableNonce(
            {
              nonce: 'EkSnNWid2cvwEVnVx9aBqawnmiCNiDgp3gUdkDPTKN1N' as Nonce,
              nonceAccountAddress: nonceAccount,
              nonceAuthorityAddress: wallet.address,
            },
            m,
          ),
      )
      assertRejected(() => verify(encode(compileTransaction(message))), 'durable_nonce')
    })

    test('a different wallet is connected than the one the transaction was built for', () => {
      assertRejected(() => verify(encode(buildTx()), { wallet: attacker.address }), 'wrong_fee_payer')
    })
  })

  describe('rejects expired or unverifiable lifetimes', () => {
    test('current block height equals lastValidBlockHeight', () => {
      assertRejected(() => verify(encode(buildTx()), { currentBlockHeight: 500n }), 'expired')
    })

    test('current block height past lastValidBlockHeight', () => {
      assertRejected(() => verify(encode(buildTx()), { currentBlockHeight: 900n }), 'expired')
    })

    test('block height unknown', () => {
      assertRejected(() => verify(encode(buildTx()), { currentBlockHeight: null }), 'unknown_block_height')
    })
  })

  describe('rejects malformed input', () => {
    for (const [name, value] of [
      ['empty string', ''],
      ['not base64', 'not base64!!'],
      ['random bytes', toBase64(new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8]))],
      ['zero signatures header only', toBase64(new Uint8Array([0]))],
    ] as const) {
      test(name, () => assertRejected(() => verify(value), 'malformed'))
    }

    test('truncated transaction', () => {
      const bytes = getTransactionEncoder().encode(buildTx())
      assertRejected(() => verify(toBase64(bytes.slice(0, bytes.length - 10))), 'malformed')
    })

    test('trailing bytes appended', () => {
      const bytes = getTransactionEncoder().encode(buildTx())
      const padded = new Uint8Array(bytes.length + 4)
      padded.set(bytes)
      assertRejected(() => verify(toBase64(padded)), 'malformed')
    })
  })
})

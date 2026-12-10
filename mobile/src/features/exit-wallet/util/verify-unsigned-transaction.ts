import {
  getBase64Encoder,
  getCompiledTransactionMessageDecoder,
  getCompiledTransactionMessageEncoder,
  getTransactionDecoder,
} from '@solana/kit'

// NOTE: this module must stay free of React Native / path-alias imports so it
// can be unit-tested with `node --test` (see verify-unsigned-transaction.test.ts).

export type UnsafeTransactionReason =
  | 'malformed'
  | 'unsupported_version'
  | 'wrong_fee_payer'
  | 'unexpected_signers'
  | 'already_signed'
  | 'durable_nonce'
  | 'expired'
  | 'unknown_block_height'

export class UnsafeTransactionError extends Error {
  readonly reason: UnsafeTransactionReason

  constructor(reason: UnsafeTransactionReason, message: string) {
    super(message)
    this.name = 'UnsafeTransactionError'
    this.reason = reason
  }
}

export interface VerifyUnsignedTransactionInput {
  /** Base64 wire transaction from POST /v1/sell/transaction. */
  transactionBase64: string
  /** The connected wallet's base58 address (expected fee payer and only signer). */
  wallet: string
  /** lastValidBlockHeight returned with the transaction. */
  lastValidBlockHeight: bigint | number
  /** Current block height from the app's own RPC (not from the EXIT backend). */
  currentBlockHeight: bigint | number | null | undefined
}

export interface VerifiedUnsignedTransaction {
  bytes: Uint8Array
  feePayer: string
  version: 'legacy' | 0
  instructionCount: number
  blocksRemaining: bigint
}

const SYSTEM_PROGRAM = '11111111111111111111111111111111'
const ADVANCE_NONCE_ACCOUNT = 4 // SystemInstruction::AdvanceNonceAccount (u32 LE)

/**
 * Client-side guard run BEFORE a backend-built transaction is sent to the
 * wallet. The backend is not trusted with keys and must not be able to make
 * the user co-sign anything other than their own exit.
 *
 * Checks, failing closed:
 *  1. Valid base64 and a well-formed legacy/v0 transaction with no trailing bytes.
 *  2. The connected wallet is the fee payer (first static account).
 *  3. The wallet is the ONLY required signer.
 *  4. No signatures are attached yet.
 *  5. It uses a recent-blockhash lifetime (no durable nonce, which never expires).
 *  6. It has not expired: currentBlockHeight < lastValidBlockHeight.
 *
 * Passing these checks does NOT sign anything. The caller must still show the
 * user what they are approving; only the wallet can produce a signature.
 */
export function verifyUnsignedExitTransaction(input: VerifyUnsignedTransactionInput): VerifiedUnsignedTransaction {
  const { transactionBase64, wallet } = input

  if (typeof transactionBase64 !== 'string' || !/^[A-Za-z0-9+/]+={0,2}$/.test(transactionBase64)) {
    throw new UnsafeTransactionError('malformed', 'Transaction is not valid base64')
  }

  let bytes: Uint8Array
  let transaction: ReturnType<ReturnType<typeof getTransactionDecoder>['decode']>
  let message: ReturnType<ReturnType<typeof getCompiledTransactionMessageDecoder>['decode']>
  try {
    bytes = new Uint8Array(getBase64Encoder().encode(transactionBase64))
    transaction = getTransactionDecoder().decode(bytes)
    message = getCompiledTransactionMessageDecoder().decode(transaction.messageBytes)
    // Reject trailing garbage: the decoder treats everything after the
    // signatures as message bytes, so re-encode the decoded message and
    // require it to reproduce messageBytes exactly.
    const reencoded = getCompiledTransactionMessageEncoder().encode(message)
    const original = transaction.messageBytes
    if (reencoded.length !== original.length || reencoded.some((b, i) => b !== original[i])) {
      throw new Error('trailing bytes')
    }
  } catch (error) {
    if (error instanceof UnsafeTransactionError) throw error
    throw new UnsafeTransactionError('malformed', 'Transaction could not be decoded')
  }

  if (message.version !== 'legacy' && message.version !== 0) {
    throw new UnsafeTransactionError(
      'unsupported_version',
      `Unsupported transaction version ${String(message.version)}`,
    )
  }
  const { header, staticAccounts, instructions } = message as {
    header: { numSignerAccounts: number }
    staticAccounts: readonly string[]
    instructions: readonly { programAddressIndex: number; data?: ArrayLike<number> }[]
  }

  if (staticAccounts[0] !== wallet) {
    throw new UnsafeTransactionError('wrong_fee_payer', 'Fee payer is not your wallet')
  }

  const signers = Object.keys(transaction.signatures)
  if (header.numSignerAccounts !== 1 || signers.length !== 1 || signers[0] !== wallet) {
    throw new UnsafeTransactionError('unexpected_signers', 'Transaction requires signers other than your wallet')
  }

  if (Object.values(transaction.signatures).some((sig) => sig != null && Array.from(sig).some((b) => b !== 0))) {
    throw new UnsafeTransactionError('already_signed', 'Transaction is already signed')
  }

  const first = instructions[0]
  if (first && staticAccounts[first.programAddressIndex] === SYSTEM_PROGRAM && first.data && first.data.length >= 4) {
    const discriminator = first.data[0] | (first.data[1] << 8) | (first.data[2] << 16) | (first.data[3] << 24)
    if (discriminator === ADVANCE_NONCE_ACCOUNT) {
      throw new UnsafeTransactionError('durable_nonce', 'Transaction uses a durable nonce and would never expire')
    }
  }

  if (input.currentBlockHeight == null) {
    throw new UnsafeTransactionError('unknown_block_height', 'Cannot confirm the transaction is still valid')
  }
  const lastValid = BigInt(input.lastValidBlockHeight)
  const current = BigInt(input.currentBlockHeight)
  if (current >= lastValid) {
    throw new UnsafeTransactionError('expired', 'Transaction has expired; request a new quote')
  }

  return {
    bytes,
    feePayer: wallet,
    version: message.version,
    instructionCount: instructions.length,
    blocksRemaining: lastValid - current,
  }
}

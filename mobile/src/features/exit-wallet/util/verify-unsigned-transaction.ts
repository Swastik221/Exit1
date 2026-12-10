import { getBase64Encoder, getCompiledTransactionMessageDecoder, getTransactionDecoder } from '@solana/kit'

export class UnsafeTransactionError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'UnsafeTransactionError'
  }
}

/**
 * Client-side guard run BEFORE a backend-built transaction is sent to the
 * wallet for signing. The backend is not trusted with keys and must not be
 * able to make the user co-sign a transaction for someone else.
 *
 * Checks:
 *  - it decodes as a Solana transaction,
 *  - the user's wallet is the fee payer (first static account),
 *  - the user's wallet is the ONLY required signer,
 *  - it carries no signatures yet.
 *
 * Returns the raw bytes to hand to the wallet.
 */
export function verifyUnsignedExitTransaction(transactionBase64: string, wallet: string): Uint8Array {
  let bytes: Uint8Array
  try {
    bytes = new Uint8Array(getBase64Encoder().encode(transactionBase64))
  } catch {
    throw new UnsafeTransactionError('Transaction is not valid base64')
  }

  const transaction = getTransactionDecoder().decode(bytes)
  const message = getCompiledTransactionMessageDecoder().decode(transaction.messageBytes)

  const feePayer = message.staticAccounts[0]
  if (feePayer !== wallet) {
    throw new UnsafeTransactionError('Fee payer is not your wallet')
  }

  const signers = Object.keys(transaction.signatures)
  if (signers.length !== 1 || signers[0] !== wallet) {
    throw new UnsafeTransactionError('Transaction requires signers other than your wallet')
  }

  if (Object.values(transaction.signatures).some((sig) => sig !== null && sig.some((b) => b !== 0))) {
    throw new UnsafeTransactionError('Transaction is already signed')
  }

  return bytes
}

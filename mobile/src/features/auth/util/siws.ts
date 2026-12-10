// Pure Sign-In With Solana helpers (unit-tested with node --test).
// No React Native imports here.

export class SignInMessageError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'SignInMessageError'
  }
}

export interface ExpectedSignIn {
  address: string
  domain: string
  uri: string
  now?: Date
  /** Reject challenges valid for longer than this (ms). Default 15 min. */
  maxLifetimeMs?: number
}

export interface ParsedSignIn {
  domain: string
  address: string
  uri: string
  chainId: string
  nonce: string
  issuedAt: Date
  expiresAt: Date
}

/**
 * Validate the server-issued SIWS message BEFORE asking the wallet to sign it,
 * so a compromised or misconfigured backend cannot get the user to sign a
 * login for another site, another wallet, or an unbounded lifetime.
 */
export function validateSignInMessage(message: string, expected: ExpectedSignIn): ParsedSignIn {
  if (typeof message !== 'string' || message.length > 2000) {
    throw new SignInMessageError('Sign-in message is missing or too long')
  }
  const lines = message.split('\n')
  const header = /^(.+) wants you to sign in with your Solana account:$/.exec(lines[0] ?? '')
  if (!header) {
    throw new SignInMessageError('Not a Sign-In With Solana message')
  }
  const field = (name: string) => {
    const line = lines.find((l) => l.startsWith(`${name}: `))
    return line ? line.slice(name.length + 2) : ''
  }
  const parsed: ParsedSignIn = {
    domain: header[1],
    address: lines[1] ?? '',
    uri: field('URI'),
    chainId: field('Chain ID'),
    nonce: field('Nonce'),
    issuedAt: new Date(field('Issued At')),
    expiresAt: new Date(field('Expiration Time')),
  }
  if (parsed.domain !== expected.domain) {
    throw new SignInMessageError(`Sign-in is for ${parsed.domain}, expected ${expected.domain}`)
  }
  if (parsed.address !== expected.address) {
    throw new SignInMessageError('Sign-in message is for a different wallet')
  }
  if (parsed.uri !== expected.uri) {
    throw new SignInMessageError('Sign-in message has an unexpected URI')
  }
  if (field('Version') !== '1' || !/^[A-Za-z0-9]{8,}$/.test(parsed.nonce)) {
    throw new SignInMessageError('Sign-in message is malformed')
  }
  if (Number.isNaN(parsed.issuedAt.getTime()) || Number.isNaN(parsed.expiresAt.getTime())) {
    throw new SignInMessageError('Sign-in message has invalid timestamps')
  }
  const now = (expected.now ?? new Date()).getTime()
  if (parsed.expiresAt.getTime() <= now) {
    throw new SignInMessageError('Sign-in request has expired; try again')
  }
  if (parsed.expiresAt.getTime() - parsed.issuedAt.getTime() > (expected.maxLifetimeMs ?? 15 * 60_000)) {
    throw new SignInMessageError('Sign-in request is valid for too long')
  }
  if (parsed.issuedAt.getTime() > now + 2 * 60_000) {
    throw new SignInMessageError('Sign-in request is dated in the future')
  }
  return parsed
}

/**
 * Wallets return either the 64-byte ed25519 signature or the message with the
 * signature appended. Accept exactly those two shapes.
 */
export function extractMessageSignature(message: Uint8Array, signed: Uint8Array): Uint8Array {
  if (signed.length === 64) {
    return signed
  }
  if (signed.length === message.length + 64 && message.every((b, i) => signed[i] === b)) {
    return signed.slice(message.length)
  }
  throw new SignInMessageError('Wallet returned an unexpected signature format')
}

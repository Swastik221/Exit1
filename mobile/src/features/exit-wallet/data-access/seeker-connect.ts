import { Platform } from 'react-native'
import type {
  SeekerConnectConfig,
  StoredAuthorization,
  WalletAvailability,
} from '@solana-mobile/seeker-connect-react-native'

/**
 * Thin, failure-tolerant wrapper over the Seeker Connect native module.
 * Seeker Connect is Android-only and requires a dev build; anywhere it is
 * unavailable (iOS, Expo Go, missing native module) we report 'unsupported'
 * so callers fall back to Mobile Wallet Adapter.
 */
export type SeekerAvailability = WalletAvailability | 'unsupported'

type SeekerModule = typeof import('@solana-mobile/seeker-connect-react-native')

let modulePromise: Promise<SeekerModule | null> | null = null

function loadModule(): Promise<SeekerModule | null> {
  if (Platform.OS !== 'android') {
    return Promise.resolve(null)
  }
  modulePromise ??= import('@solana-mobile/seeker-connect-react-native').catch((error: unknown) => {
    console.warn('[seeker-connect] native module unavailable, using Mobile Wallet Adapter', error)
    return null
  })
  return modulePromise
}

/** The official "Connect with Seeker" native button, or null where Seeker Connect is unavailable. */
export async function loadSeekerConnectButton(): Promise<SeekerModule['SeekerConnectButton'] | null> {
  const mod = await loadModule()
  return mod?.SeekerConnectButton ?? null
}

export async function configureSeekerConnect(config: SeekerConnectConfig): Promise<SeekerAvailability> {
  const mod = await loadModule()
  if (!mod) {
    return 'unsupported'
  }
  try {
    await mod.SeekerConnect.configure(config)
    return await mod.SeekerConnect.walletAvailability()
  } catch (error) {
    console.warn('[seeker-connect] configure failed, using Mobile Wallet Adapter', error)
    return 'unsupported'
  }
}

export async function seekerRestore(): Promise<StoredAuthorization | null> {
  const mod = await loadModule()
  return mod ? mod.SeekerConnect.restore() : null
}

export async function seekerConnect(): Promise<StoredAuthorization> {
  const mod = await requireModule()
  return mod.SeekerConnect.connect()
}

export async function seekerDisconnect(): Promise<void> {
  const mod = await loadModule()
  await mod?.SeekerConnect.disconnect()
}

export async function seekerSignTransaction(transaction: Uint8Array): Promise<Uint8Array> {
  const mod = await requireModule()
  const [signed] = await mod.SeekerConnect.signTransactions([transaction])
  if (!signed) {
    throw new Error('Wallet returned no signed transaction')
  }
  return signed
}

/** Sign AND submit: the wallet sends the transaction and returns its 64-byte signature. */
export async function seekerSignAndSendTransaction(
  transaction: Uint8Array,
  minContextSlot?: number,
): Promise<Uint8Array> {
  const mod = await requireModule()
  const [signature] = await mod.SeekerConnect.signAndSendTransactions(
    [transaction],
    minContextSlot != null ? { minContextSlot } : undefined,
  )
  if (!signature) {
    throw new Error('Wallet returned no transaction signature')
  }
  return signature
}

export async function seekerSignMessage(address: string, message: Uint8Array): Promise<Uint8Array> {
  const mod = await requireModule()
  const [signed] = await mod.SeekerConnect.signMessages([address], [message])
  if (!signed) {
    throw new Error('Wallet returned no signed message')
  }
  return signed
}

async function requireModule(): Promise<SeekerModule> {
  const mod = await loadModule()
  if (!mod) {
    throw new Error('Seeker Connect is not available on this device')
  }
  return mod
}

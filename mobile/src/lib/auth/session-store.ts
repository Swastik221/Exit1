import * as SecureStore from 'expo-secure-store'

/**
 * The backend session token (opaque bearer). Kept in the OS keystore via
 * expo-secure-store and mirrored in memory for synchronous request signing.
 * It is never logged.
 */
export interface StoredSession {
  token: string
  wallet: string
  expiresAt: string
}

const KEY = 'exit.session.v1'
let current: StoredSession | null = null
const listeners = new Set<(s: StoredSession | null) => void>()

export function currentSession(): StoredSession | null {
  if (current && Date.parse(current.expiresAt) <= Date.now()) {
    current = null
  }
  return current
}

export async function loadSession(): Promise<StoredSession | null> {
  try {
    const raw = await SecureStore.getItemAsync(KEY)
    const parsed = raw ? (JSON.parse(raw) as StoredSession) : null
    current = parsed && Date.parse(parsed.expiresAt) > Date.now() ? parsed : null
  } catch {
    current = null
  }
  emit()
  return current
}

export async function saveSession(s: StoredSession): Promise<void> {
  current = s
  await SecureStore.setItemAsync(KEY, JSON.stringify(s))
  emit()
}

export async function clearSession(): Promise<void> {
  current = null
  await SecureStore.deleteItemAsync(KEY).catch(() => undefined)
  emit()
}

export function onSessionChange(fn: (s: StoredSession | null) => void): () => void {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

function emit() {
  for (const fn of listeners) fn(current)
}

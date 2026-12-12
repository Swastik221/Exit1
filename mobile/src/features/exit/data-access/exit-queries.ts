import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { exitApi } from '@/lib/api/exit-api'

export const exitKeys = {
  health: ['exit', 'health'] as const,
  holdings: (wallet: string) => ['exit', 'holdings', wallet] as const,
  watches: (wallet: string) => ['exit', 'watches', wallet] as const,
  alerts: (wallet: string) => ['exit', 'alerts', wallet] as const,
  token: (mint: string, wallet: string | null) => ['exit', 'token', mint, wallet ?? ''] as const,
  sell: (signature: string) => ['exit', 'sell', signature] as const,
}

export function useBackendHealth() {
  return useQuery({
    queryKey: exitKeys.health,
    queryFn: ({ signal }) => exitApi.health(signal),
    refetchInterval: 30_000,
    retry: 1,
  })
}

export function useHoldings(wallet: string | null, refetchMs?: number) {
  return useQuery({
    queryKey: exitKeys.holdings(wallet ?? ''),
    queryFn: ({ signal }) => exitApi.holdings(wallet!, signal),
    enabled: !!wallet,
    refetchInterval: refetchMs,
    select: (res) => res.items,
  })
}

/** Full holdings response (asOf, attribution, demo label); refetched every 60s. */
export function useHoldingsResponse(wallet: string | null, refetchMs = 60_000) {
  return useQuery({
    queryKey: exitKeys.holdings(wallet ?? ''),
    queryFn: ({ signal }) => exitApi.holdings(wallet!, signal),
    enabled: !!wallet,
    refetchInterval: refetchMs,
  })
}

export function useWatches(wallet: string | null) {
  return useQuery({
    queryKey: exitKeys.watches(wallet ?? ''),
    queryFn: ({ signal }) => exitApi.watches(wallet!, signal),
    enabled: !!wallet,
    select: (res) => res.items,
  })
}

export function useAlerts(wallet: string | null) {
  return useQuery({
    queryKey: exitKeys.alerts(wallet ?? ''),
    queryFn: ({ signal }) => exitApi.alerts(wallet!, signal),
    enabled: !!wallet,
    refetchInterval: 30_000,
    select: (res) => res.items,
  })
}

export function useTokenDetail(mint: string, wallet: string | null) {
  return useQuery({
    queryKey: exitKeys.token(mint, wallet),
    queryFn: ({ signal }) => exitApi.token(mint, wallet, signal),
    refetchInterval: 15_000,
  })
}

function useInvalidateWalletData(wallet: string) {
  const qc = useQueryClient()
  return () => {
    void qc.invalidateQueries({ queryKey: exitKeys.watches(wallet) })
    void qc.invalidateQueries({ queryKey: exitKeys.holdings(wallet) })
    void qc.invalidateQueries({ queryKey: exitKeys.alerts(wallet) })
    void qc.invalidateQueries({ queryKey: ['exit', 'token'] })
  }
}

export function useCreateWatch(wallet: string) {
  const invalidate = useInvalidateWalletData(wallet)
  return useMutation({
    mutationFn: (mint: string) =>
      exitApi.createWatch({ pubkey: wallet, mint, rule: { type: 'liquidity_drop', dropPct: 25, windowMin: 60 } }),
    onSuccess: invalidate,
  })
}

export function useDeleteWatch(wallet: string) {
  const invalidate = useInvalidateWalletData(wallet)
  return useMutation({
    mutationFn: (watchId: number) => exitApi.deleteWatch(watchId, wallet),
    onSuccess: invalidate,
  })
}

export function useStartDemo(wallet: string) {
  const invalidate = useInvalidateWalletData(wallet)
  return useMutation({
    mutationFn: () => exitApi.demoStart(wallet),
    onSuccess: invalidate,
  })
}

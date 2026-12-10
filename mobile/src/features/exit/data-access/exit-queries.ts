import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'

import { exitApi } from '@/lib/api/exit-api'

export const exitKeys = {
  health: ['exit', 'health'] as const,
  watchlist: (wallet: string) => ['exit', 'watchlist', wallet] as const,
  alerts: (wallet: string) => ['exit', 'alerts', wallet] as const,
}

export function useBackendHealth() {
  return useQuery({
    queryKey: exitKeys.health,
    queryFn: ({ signal }) => exitApi.health(signal),
    refetchInterval: 30_000,
    retry: 1,
  })
}

export function useWatchlist(wallet: string | undefined) {
  return useQuery({
    queryKey: exitKeys.watchlist(wallet ?? ''),
    queryFn: ({ signal }) => exitApi.watchlist(wallet!, signal),
    enabled: !!wallet,
    select: (res) => res.items,
  })
}

export function useAlerts(wallet: string | undefined) {
  return useQuery({
    queryKey: exitKeys.alerts(wallet ?? ''),
    queryFn: ({ signal }) => exitApi.alerts(wallet!, signal),
    enabled: !!wallet,
    refetchInterval: 60_000,
    select: (res) => res.items,
  })
}

export function useAddToWatchlist(wallet: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (mint: string) => exitApi.addToWatchlist(wallet, mint),
    onSuccess: () => qc.invalidateQueries({ queryKey: exitKeys.watchlist(wallet) }),
  })
}

export function useRemoveFromWatchlist(wallet: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (mint: string) => exitApi.removeFromWatchlist(wallet, mint),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: exitKeys.watchlist(wallet) })
      void qc.invalidateQueries({ queryKey: exitKeys.alerts(wallet) })
    },
  })
}

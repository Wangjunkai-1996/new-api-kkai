/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useQuery } from '@tanstack/react-query'
import axios from 'axios'
import { useCallback } from 'react'

import { statusQueryOptions } from '@/lib/status-query'

import { getWalletUsageOverview } from '../api'
import { useWalletPaymentIdentity } from './use-wallet-payment-flow'

export function useWalletUsageOverview(visible: boolean) {
  const identity = useWalletPaymentIdentity()
  const platformSession = identity[1] === 0 && !!identity[2] && !!identity[3]
  const status = useQuery(statusQueryOptions)
  const supported =
    visible &&
    platformSession &&
    status.data?.member_wallet_usage_overview_enabled === true

  const query = useQuery({
    queryKey: ['wallet-payment', ...identity, 'usage-overview'],
    queryFn: ({ signal }) => getWalletUsageOverview(signal),
    enabled: supported,
    staleTime: 10_000,
    refetchOnWindowFocus: true,
    refetchOnReconnect: true,
    refetchInterval: (current) => {
      const status = axios.isAxiosError(current.state.error)
        ? current.state.error.response?.status
        : undefined
      return status !== 401 &&
        status !== 403 &&
        status !== 404 &&
        status !== 429 &&
        (current.state.data?.member_wallet_reserved_count ?? 0) > 0
        ? 30_000
        : false
    },
    refetchIntervalInBackground: false,
    retry: false,
    meta: { errorToast: false },
  })

  const statusCode = axios.isAxiosError(query.error)
    ? query.error.response?.status
    : undefined
  // A mixed fleet can advertise the capability while this request hits an
  // older backend. Use the legacy view for that response.
  const enabled = supported && statusCode !== 404
  const canShowData = enabled && statusCode !== 401 && statusCode !== 403

  const refetch = query.refetch
  const refresh = useCallback(() => {
    if (supported) void refetch()
  }, [supported, refetch])

  return {
    enabled,
    snapshot: canShowData ? query.data : undefined,
    loading: enabled && query.isPending,
    refreshing: enabled && query.isFetching,
    error: enabled ? query.error : null,
    errorUpdatedAt: query.errorUpdatedAt,
    dataUpdatedAt: query.dataUpdatedAt,
    refresh,
  }
}

// A successful newer balance supersedes a snapshot only when usage refresh failed.
export function walletBalanceSnapshot(
  usage: ReturnType<typeof useWalletUsageOverview> | undefined,
  balanceUpdatedAt?: number
) {
  if (usage?.error && (balanceUpdatedAt ?? 0) > usage.dataUpdatedAt) {
    return undefined
  }
  return usage?.snapshot
}

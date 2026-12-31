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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef } from 'react'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { parseReceiptResponse, receiptRetryAt } from './receipt-response'
import type { Notice, Page } from './schema'

export function useQualityIdentity() {
  return useAuthStore(({ auth }) =>
    [location.host, auth.user?.id, auth.user?.role, auth.session?.sid].join('/')
  )
}

const prefix = '/api/quality/self/'
export function useReceipt<T>(
  path: string,
  params?: Record<string, string | number | undefined>,
  enabled = true
) {
  const identity = useQualityIdentity()
  return useQuery({
    enabled,
    meta: { errorToast: false },
    queryKey: ['kkai', 'quality', identity, path, params],
    queryFn: async ({ signal }) => {
      const { data } = await api.get<{
        success: boolean
        data?: T
        message?: string
      }>(prefix + path, {
        params,
        signal,
        disableDuplicate: true,
        skipErrorHandler: true,
        skipBusinessError: true,
      })
      if (!data.success || data.data == null) {
        throw new Error(data.message || 'Unavailable')
      }
      return parseReceiptResponse(path, data.data, params) as T
    },
    retry: false,
    gcTime: 0,
    staleTime: path === 'overview' || path === 'notifications' ? 15000 : 0,
    refetchInterval: ({ state }) =>
      Math.max(
        60000,
        receiptRetryAt(state.error, state.errorUpdatedAt) - Date.now()
      ),
    refetchOnMount: ({ state }) =>
      receiptRetryAt(state.error, state.errorUpdatedAt) <= Date.now(),
    refetchIntervalInBackground: false,
  })
}

export function useReadNotice() {
  const client = useQueryClient()
  const identity = useQualityIdentity()
  return useMutation({
    retry: false,
    meta: { errorToast: false },
    mutationKey: ['kkai', 'quality', identity, 'read'],
    mutationFn: async (notice: Pick<Notice, 'id' | 'revision'>) => {
      const { data } = await api.put(
        `${prefix}notifications/${encodeURIComponent(notice.id)}/read`,
        { expected_revision: notice.revision },
        { skipErrorHandler: true, skipBusinessError: true }
      )
      if (!data.success || data.data !== true) {
        throw new Error(data.message || 'Unavailable')
      }
    },
    onSettled: async () => {
      await Promise.all(
        ['notifications', 'overview'].map((path) =>
          client.invalidateQueries({
            queryKey: ['kkai', 'quality', identity, path],
          })
        )
      )
    },
  })
}

// Only a new delivery or a new revision changes the financial records.
// Marking the same delivery as read must not refetch the entire console.
export function useRefundNotifications(enabled: boolean) {
  const client = useQueryClient()
  const identity = useQualityIdentity()
  const mountedIdentity = useRef(identity)
  useEffect(() => {
    const old = mountedIdentity.current
    if (old === identity) return
    mountedIdentity.current = identity
    for (const scope of ['quality', 'quality-animation']) {
      client.removeQueries({ queryKey: ['kkai', scope, old] })
    }
  }, [client, identity])
  const result = useReceipt<Page<Notice>>(
    'notifications',
    { p: 1, page_size: 10 },
    enabled
  )
  const revisions = result.data?.items
    ?.map((item) => [item.id, item.revision].join('/'))
    .join(',')
  const previous = useRef<{ identity: string; revisions: string } | null>(null)
  useEffect(() => {
    if (!enabled || result.isError || revisions == null) return
    const last = previous.current
    previous.current = { identity, revisions }
    if (!last || last.identity !== identity || last.revisions === revisions) {
      return
    }
    const { user, session } = useAuthStore.getState().auth
    if (
      !user ||
      !session ||
      [location.host, user.id, user.role, session.sid].join('/') !== identity
    ) {
      return
    }
    void client
      .invalidateQueries({
        predicate: ({ queryKey: key }) =>
          (key[0] === 'kkai' &&
            key[1] === 'quality' &&
            key[2] === identity &&
            key[3] !== 'notifications') ||
          (key[0] === 'logs' && key[2] === 'self' && key[8] === identity) ||
          (key[0] === 'wallet-payment' &&
            key[1] === location.host &&
            key[2] === 0 &&
            key[3] === user.id &&
            key[4] === session.sid &&
            (key[5] === 'balance' || key[5] === 'usage-overview')) ||
          (key[0] === 'membership' && key[1] === user.id && key[2] === 'self'),
      })
      .then(() => {
        const balance = client.getQueryState<{ quota: number }>([
          'wallet-payment',
          location.host,
          0,
          user.id,
          session.sid,
          'balance',
        ])
        const auth = useAuthStore.getState().auth
        if (
          auth.session?.sid === session.sid &&
          auth.user?.id === user.id &&
          auth.user.role === user.role &&
          balance?.status === 'success' &&
          !balance.isInvalidated &&
          balance.data &&
          Number.isSafeInteger(balance.data.quota)
        ) {
          auth.setUser({ ...auth.user, quota: balance.data.quota })
        }
      })
  }, [client, identity, revisions, enabled, result.isError])
  return result
}

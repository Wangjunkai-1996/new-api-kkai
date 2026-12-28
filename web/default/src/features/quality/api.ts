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
      return data.data
    },
    retry: false,
    gcTime: 0,
    refetchInterval: 60_000,
    refetchIntervalInBackground: false,
  })
}

export function useReadNotice() {
  const client = useQueryClient()
  const identity = useQualityIdentity()
  return useMutation({
    mutationFn: async (notice: Notice) => {
      const { data } = await api.put(
        `${prefix}notifications/${encodeURIComponent(notice.id)}/read`,
        { expected_revision: notice.revision }
      )
      if (!data.success) throw new Error(data.message || 'Unavailable')
    },
    onSettled: () =>
      client.invalidateQueries({
        queryKey: ['kkai', 'quality', identity, 'notifications'],
      }),
  })
}

// Only a new delivery or a new revision changes the financial records.
// Marking the same delivery as read must not refetch the entire console.
export function useRefundNotifications(enabled: boolean) {
  const client = useQueryClient()
  const identity = useQualityIdentity()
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
    void client.invalidateQueries({
      predicate: ({ queryKey: key }) =>
        (key[0] === 'kkai' &&
          key[1] === 'quality' &&
          key[2] === identity &&
          key[3] !== 'notifications') ||
        (key[0] === 'logs' && key[2] === 'self') ||
        key[0] === 'wallet-payment' ||
        key[0] === 'membership',
    })
  }, [client, identity, revisions, enabled, result.isError])
  return result
}

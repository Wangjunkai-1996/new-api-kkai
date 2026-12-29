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
import { isAxiosError } from 'axios'
import { useLayoutEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { useQualityIdentity } from '@/features/quality/api'
import { useMainAccount } from '@/features/quality/hooks'
import type { GroupQuality, Page } from '@/features/quality/schema'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

export type AdminGroup = GroupQuality & {
  group_key: string
  model: string
  covered_models: string[] | null
  supports_initial_window?: boolean
  blocked_reason?: string
}
export type Schedule = {
  version: string
  settlement_time: string
  paused: boolean
  promotion_enabled: boolean
}
export type Simulation = {
  window?: { start_ms: number; end_ms: number }
  id: string
  group_uid: string
  day: string
  state: string
  version: string
  policy_version: string
  count: number
  matched: number
  verified_count: number
  replay_quota?: string
  wallet_quota?: string
  membership_quota?: string
  subscription_quota?: string
  review_count: number
  pending_quota: string
}
export type Batch = {
  batch_id: string
  day: string
  delivery_day: string
  state: string
  version: string
  credited_count: number
  credited_users?: number
  day_pending_quota?: string
  day_review_count?: number
  refunded_quota: string
}
export type Review = {
  request_id?: string
  settled_at_ms?: number
  id: string
  group_uid: string
  event_id: string
  charge_id?: string
  start_at_ms: number
  end_at_ms: number
  version: string
  state: string
  reason: string
  evidence?: string
}
export type Incident = {
  event_id: string
  group_key: string
  start_at_ms: number
  end_at_ms: number
  policy_version: string
  evidence_state: string
  confirmed_until_ms: number
  start_probe_id: string
  end_probe_id?: string
}
export type QualityAction =
  | { kind: 'settings'; settings: Schedule }
  | { kind: 'simulate'; group: AdminGroup; initialWindow?: boolean }
  | { kind: 'disable'; group: AdminGroup }
  | { kind: 'enable'; group: AdminGroup; simulation: Simulation }
  | { kind: 'verify'; simulation: Simulation }
  | { kind: 'retry'; batch: Batch }
  | { kind: 'resolve'; review: Review }
export type WriteBody = {
  path: string
  method: 'put' | 'post'
  data: Record<string, string | boolean | number>
}
type Response<T> = { success: boolean; data?: T; message?: string }

const prefix = '/api/admin/quality/'
const scope = ['system-options', 'quality-admin'] as const

export function useAdminQuality<T>(
  path: string,
  params?: Record<string, string | number | undefined>,
  enabled = true
) {
  const identity = useQualityIdentity()
  const available = useMainAccount()
  const root = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  return useQuery({
    queryKey: [...scope, identity, available, path, params],
    enabled: available && root && enabled,
    queryFn: async ({ signal }) => {
      const { data } = await api.get<Response<T>>(prefix + path, {
        signal,
        params,
        disableDuplicate: true,
        skipErrorHandler: true,
      })
      requireServerSuccess(data)
      if (data.success !== true || data.data == null) {
        throw new Error('Unavailable')
      }
      return data.data
    },
    gcTime: 0,
    retry: false,
    staleTime: 10_000,
    meta: { errorToast: false },
  })
}

export function useQualityGroups(enabled = true) {
  return useAdminQuality<Pick<Page<AdminGroup>, 'items'>>(
    'groups',
    undefined,
    enabled
  )
}

export function useQualityWrite(onDone: () => void) {
  const identity = useQualityIdentity()
  const { t } = useTranslation()
  const client = useQueryClient()
  const pending = useRef(new Map<string, string>())
  // The dialog belongs to one signed-in administrator. A response arriving
  // after unmount must not refresh or surface errors in another session.
  const active = useRef(false)
  useLayoutEffect(() => {
    active.current = true
    return () => {
      active.current = false
    }
  }, [])
  async function refresh() {
    await Promise.all([
      client.invalidateQueries({ queryKey: ['kkai', 'group-status'] }),
      client.invalidateQueries({ queryKey: ['system-options'] }),
    ])
  }
  return useMutation({
    mutationFn: async (op: WriteBody) => {
      if (!active.current) return
      const fingerprint = JSON.stringify([identity, op])
      const key = pending.current.get(fingerprint) ?? crypto.randomUUID()
      pending.current.set(fingerprint, key)
      const { data } = await api[op.method]<Response<unknown>>(
        prefix + op.path,
        op.data,
        { headers: { 'Idempotency-Key': key }, skipErrorHandler: true }
      )
      requireServerSuccess(data)
      if (data.success !== true) throw new Error('Unavailable')
    },
    retry: false,
    onSuccess: async () => {
      if (!active.current) return
      await refresh()
      if (!active.current) return
      toast.success(t('Saved successfully'))
      onDone()
    },
    onError: async (error) => {
      if (!active.current) return
      await refresh()
      if (!active.current) return
      if (
        isAxiosError<{ code?: string }>(error) &&
        error.response?.status === 409
      ) {
        if (error.response.data.code === 'MISSING_CHARGE_COVERAGE') {
          toast.error(t('Missing charge coverage'))
          onDone()
          return
        }
        toast.error(
          t('The version changed. Review the latest data and try again.')
        )
        onDone()
        return
      }
      handleServerError(error)
    },
    meta: { errorToast: false },
  })
}

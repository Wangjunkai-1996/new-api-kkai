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

import { useAuthStore } from '@/stores/auth-store'

import {
  cashoutAdminCapabilitiesSchema,
  cashoutAdminPath,
  cashoutCapabilitiesSchema,
  cashoutUserPath,
  readCashout,
  cashoutQueueSchema,
  cashPreviewSchema,
} from './api'
import { invitationKey, useCashoutActor } from './use-command'

export function useCashoutCapabilities(enabled: boolean) {
  const actor = useCashoutActor()
  const userId = useAuthStore((state) => state.auth.user?.id)
  return useQuery({
    queryKey: [...invitationKey, 'cashout-capabilities', 'user', actor],
    queryFn: ({ signal }) =>
      readCashout(
        `${cashoutUserPath}/capabilities`,
        cashoutCapabilitiesSchema,
        signal
      ),
    enabled: Boolean(userId) && enabled,
    staleTime: 30_000,
    refetchInterval: enabled && userId ? 30_000 : false,
    retry: false,
    meta: { errorToast: false },
  })
}
export function useAdminCashouts(enabled: boolean) {
  const actor = useCashoutActor()
  return useQuery({
    queryKey: [...invitationKey, 'cashout-capabilities', 'admin', actor],
    queryFn: ({ signal }) =>
      readCashout(
        `${cashoutAdminPath}/capabilities`,
        cashoutAdminCapabilitiesSchema,
        signal
      ),
    enabled,
    staleTime: 30_000,
    refetchInterval: enabled ? 30_000 : false,
    retry: false,
    meta: { errorToast: false },
  })
}

export type CashoutQueueFilter = {
  cashoutId?: string
  userId?: number
  from?: string
  to?: string
}

export function useCashoutQueue(
  enabled: boolean,
  status: string,
  page: number,
  filter: CashoutQueueFilter = {}
) {
  const actor = useCashoutActor()
  return useQuery({
    queryKey: [...invitationKey, 'cashout-queue', actor, status, page, filter],
    queryFn: ({ signal }) =>
      readCashout(cashoutAdminPath, cashoutQueueSchema, signal, {
        page,
        pageSize: 20,
        ...filter,
        ...(status ? { cashStatus: status } : {}),
      }),
    enabled,
    refetchInterval: enabled ? 30_000 : false,
    retry: false,
    meta: { errorToast: false },
  })
}

export function useCashoutPreview(enabled: boolean) {
  const actor = useCashoutActor()
  return useQuery({
    queryKey: [...invitationKey, 'cashout-preview', actor],
    queryFn: ({ signal }) =>
      readCashout(
        `${cashoutUserPath}/quotes/preview`,
        cashPreviewSchema,
        signal
      ),
    enabled,
    staleTime: 15_000,
    refetchInterval: enabled ? 30_000 : false,
    retry: false,
    meta: { errorToast: false },
  })
}

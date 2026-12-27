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

import { requireInvitationData } from '../api/result'
import { getSalesProfile } from '../api/sales'
import { getInvitationFeatureStatus } from '../api/status'
import { useCashoutCapabilities } from '../cashout/use-capabilities'
import {
  deriveInvitationAccess,
  DISABLED_INVITATION_STATUS,
  normalizeInvitationStatus,
} from '../status'

export const INVITATION_STATUS_QUERY_KEY = ['kkai', 'invitations', 'status']

export const useInvitationFeatureStatus = (enabled = true) => {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const hasUser =
    userId !== undefined && Number.isSafeInteger(userId) && userId > 0
  const query = useQuery({
    queryKey: INVITATION_STATUS_QUERY_KEY,
    queryFn: async () => {
      const response = await getInvitationFeatureStatus()
      const data = requireInvitationData(
        response,
        'Failed to load invitation settings'
      )
      const status = normalizeInvitationStatus(response)
      return {
        ...status,
        confirmedOrderRebateEnabled:
          status.available && typeof data?.orderRebateEnabled === 'boolean'
            ? data.orderRebateEnabled
            : undefined,
      }
    },
    enabled,
    meta: { errorToast: false },
    retry: false,
    staleTime: 60_000,
    gcTime: 5 * 60_000,
  })
  const status = (enabled && query.data) || DISABLED_INVITATION_STATUS
  const profileEnabled = status.available && hasUser
  const profileQuery = useQuery({
    queryKey: ['kkai', 'invitations', 'sales-profile', userId],
    queryFn: async () =>
      requireInvitationData(
        await getSalesProfile(),
        'Failed to load sales account'
      ),
    enabled: profileEnabled,
    meta: { errorToast: false },
    retry: false,
    staleTime: 60_000,
  })
  const cashoutQuery = useCashoutCapabilities(enabled && hasUser)
  const cashouts = cashoutQuery.isSuccess ? cashoutQuery.data : undefined
  const hasCashHistory = cashouts?.hasCashHistory === true
  const access = deriveInvitationAccess(status, profileQuery.data)
  const accessError = enabled
    ? query.error || (profileEnabled ? profileQuery.error : null)
    : null
  const isPending =
    query.isPending ||
    (profileEnabled && profileQuery.isPending) ||
    (!access.userVisible && hasUser && cashoutQuery.isPending)
  const cashEnabled =
    !access.salesVisible &&
    status.rebateCashoutEnabled === true &&
    access.userVisible
  const historyOnly = !access.userVisible && hasCashHistory

  return {
    userId: hasUser ? userId : undefined,
    confirmedOrderRebateEnabled:
      enabled && query.isSuccess
        ? query.data.confirmedOrderRebateEnabled
        : undefined,
    query,
    accessError,
    retryAccess: () =>
      query.isError ? query.refetch() : profileQuery.refetch(),
    isPending,
    status,
    ...access,
    cashouts,
    cashEnabled,
    cashoutQuery,
    hasCashHistory,
    historyOnly,
    rebateManagementVisible:
      access.rebateManagementVisible || cashEnabled || hasCashHistory,
    userVisible:
      hasUser &&
      (access.userVisible || hasCashHistory) &&
      !isPending &&
      !accessError,
    userNavigationVisible:
      access.userVisible ||
      hasCashHistory ||
      (enabled &&
        hasUser &&
        (query.isError || (profileEnabled && !profileQuery.isSuccess))),
  }
}

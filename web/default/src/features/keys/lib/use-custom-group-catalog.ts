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
import { useMemo } from 'react'

import { getMembershipSelf } from '@/features/membership/api'
import { useSiteConfig } from '@/features/site-config'
import { toUserGroupOption, type UserGroupInfo } from '@/lib/group-display'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getTokenAutoGroups } from '../api'
import type { ApiKeyGroupOption } from '../components/api-key-group-combobox'
import { CUSTOM_GROUP } from '../constants'

export function useUserGroupOptions(groups?: Record<string, UserGroupInfo>) {
  return useMemo<ApiKeyGroupOption[]>(
    () =>
      Object.entries(groups ?? {}).map(([key, info]) =>
        toUserGroupOption(key, info)
      ),
    [groups]
  )
}

export function useCustomGroupCatalog(
  groups: ApiKeyGroupOption[],
  hasCapability: boolean,
  active: boolean
) {
  const site = useSiteConfig()
  const userId = useAuthStore((s) => s.auth.user?.id)
  const supported = hasCapability && site.data?.tenant_id === 0
  const membership = useQuery({
    queryKey: ['membership', userId, 'self'],
    queryFn: getMembershipSelf,
    enabled: Boolean(userId) && site.data?.tenant_id === 0 && active,
    staleTime: 15000,
    retry: false,
    meta: { errorToast: false },
  })
  const query = useQuery({
    queryKey: ['token-auto-groups', CUSTOM_GROUP, userId],
    queryFn: async () =>
      requireServerSuccess(await getTokenAutoGroups(CUSTOM_GROUP)).data,
    enabled: supported && active,
    staleTime: 30_000,
    retry: false,
  })
  const data = supported && active ? query.data : undefined
  const options = useMemo(() => {
    const self = membership.isError ? undefined : membership.data
    const discounts = new Map(
      self?.discounts
        ?.filter(
          (quote) =>
            quote.enabled &&
            quote.membership_ratio >= 0 &&
            quote.membership_ratio < quote.wallet_ratio
        )
        .map((quote) => [quote.group_key, quote])
    )
    if (!data && !discounts.size) return groups
    return groups.map((group) => {
      const models =
        data?.models && Object.hasOwn(data.models, group.value)
          ? data.models[group.value]
          : undefined
      const quote = discounts.get(group.value)
      const option = quote
        ? {
            ...group,
            walletRatio: quote.wallet_ratio,
            ratio: quote.membership_ratio,
          }
        : group
      return Array.isArray(models) ? { ...option, models } : option
    })
  }, [data, groups, membership.data, membership.isError])
  const candidates = useMemo(() => {
    const available = new Set(data?.groups)
    return options.filter(
      (group) =>
        available.has(group.value) &&
        group.value !== CUSTOM_GROUP &&
        group.value !== 'auto' &&
        !group.isAuto &&
        !group.disabled
    )
  }, [options, data])
  return {
    supported,
    query,
    options,
    candidates,
    sitePending: hasCapability && site.isPending,
  }
}

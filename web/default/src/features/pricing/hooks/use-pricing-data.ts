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

import { useStatus } from '@/hooks/use-status'
import { normalizeAutoGroupChains } from '@/lib/auto-groups'
import { resolveGroupDisplayName } from '@/lib/group-display'
import { getCurrentHost } from '@/lib/host-scope'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getPricing } from '../api'
import { FILTER_ALL } from '../constants'
import { getSelectableGroups } from '../lib/model-helpers'

/**
 * Recharge prices are entered in the configured display currency. The model
 * square's billing formatter expects a USD amount and applies the currency
 * conversion itself, so USD and token displays must keep the effective rate
 * at 1. CNY uses the USD exchange rate; CUSTOM uses its own configured rate.
 */
export function getEffectiveUsdExchangeRate(
  displayType: string | undefined,
  usdExchangeRate: number,
  customCurrencyExchangeRate = 1
): number {
  if (displayType === 'CUSTOM') {
    return Math.max(customCurrencyExchangeRate, 0.001)
  }
  if (displayType !== 'CNY') return 1
  return Math.max(usdExchangeRate, 0.001)
}

export function usePricingData(enabled = true) {
  const { status } = useStatus()
  const userId = useAuthStore((state) => state.auth.user?.id)

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['pricing', getCurrentHost(), userId],
    queryFn: async () => requireServerSuccess(await getPricing()),
    staleTime: 30_000,
    enabled,
  })

  // Ensure rates never reach zero to prevent division errors
  const priceRate = useMemo(
    () => Math.max((status?.price as number) ?? 1, 0.001),
    [status?.price]
  )
  const usdExchangeRate = useMemo(
    () =>
      getEffectiveUsdExchangeRate(
        status?.quota_display_type,
        Math.max((status?.usd_exchange_rate as number) ?? priceRate, 0.001),
        Math.max((status?.custom_currency_exchange_rate as number) ?? 1, 0.001)
      ),
    [
      status?.quota_display_type,
      status?.usd_exchange_rate,
      status?.custom_currency_exchange_rate,
      priceRate,
    ]
  )

  const autoGroupChains = useMemo(
    () => normalizeAutoGroupChains(data?.auto_group_chains, data?.auto_groups),
    [data?.auto_group_chains, data?.auto_groups]
  )

  const availableGroups = useMemo(
    () => getSelectableGroups(data?.usable_group ?? {}, autoGroupChains),
    [data?.usable_group, autoGroupChains]
  )

  const models = useMemo(() => {
    if (!data?.data) return []

    const vendorMap = new Map((data.vendors ?? []).map((v) => [v.id, v]))

    const membershipGroupRatio = data.membership_group_quotes?.some(
      (quote) => quote.enabled && quote.membership_ratio < quote.wallet_ratio
    )
      ? {
          ...data.group_ratio,
          ...Object.fromEntries(
            data.membership_group_quotes
              .filter((quote) => quote.enabled)
              .map((quote) => [quote.group_key, quote.membership_ratio])
          ),
        }
      : undefined

    const limits = Object.entries(data.request_rate_limits ?? {}).map(
      ([group, limit]) => ({
        ...limit,
        group,
        name: resolveGroupDisplayName(
          group,
          data.group_display_names,
          data.usable_group?.[group]
        ),
      })
    )
    return data.data.map((model) => {
      const vendor = model.vendor_id
        ? vendorMap.get(model.vendor_id)
        : undefined
      // Expand the API wildcard once so filters, estimates and the table use the same groups.
      const groups = model.enable_groups?.includes(FILTER_ALL)
        ? availableGroups
        : (model.enable_groups ?? [])
      return {
        ...model,
        key: model.model_name,
        enable_groups: groups,
        requestLimits: limits.filter((limit) => groups.includes(limit.group)),
        vendor_name: vendor?.name,
        vendor_icon: vendor?.icon,
        vendor_description: vendor?.description,
        group_ratio: model.group_ratio ?? data.group_ratio,
        membership_group_ratio: membershipGroupRatio,
      }
    })
  }, [data, availableGroups])

  const groupDisplayNames = useMemo(() => {
    const usableGroups = data?.usable_group ?? {}
    const configuredNames = data?.group_display_names
    const names: Record<string, string> = {}

    for (const [group, description] of Object.entries(usableGroups)) {
      names[group] = resolveGroupDisplayName(
        group,
        configuredNames,
        description
      )
    }

    // Keep labels for metadata that may be returned before the usable-group
    // map is refreshed, while still preferring the canonical key at render
    // time when no usable group is present.
    for (const group of Object.keys(configuredNames ?? {})) {
      if (!names[group]) {
        names[group] = resolveGroupDisplayName(group, configuredNames)
      }
    }

    return names
  }, [data])

  return {
    models,
    vendors: data?.vendors ?? [],
    groupRatio: data?.group_ratio ?? {},
    usableGroup: data?.usable_group ?? {},
    groupDisplayNames,
    endpointMap: data?.supported_endpoint ?? {},
    autoGroups: data?.auto_groups ?? [],
    autoGroupChains,
    availableGroups,
    modelOrder: data?.model_order,
    isLoading,
    error,
    refetch,
    priceRate,
    usdExchangeRate,
  }
}

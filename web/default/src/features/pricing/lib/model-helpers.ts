import { isAutoGroupName, type AutoGroupChains } from '@/lib/auto-groups'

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
import { EXCLUDED_GROUPS, FILTER_ALL, QUOTA_TYPE_VALUES } from '../constants'
import type { PricingModel, PricingUsableGroup } from '../types'

// ----------------------------------------------------------------------------
// Model Helper Utilities
// ----------------------------------------------------------------------------

export function getSelectableGroups(
  usableGroup: PricingUsableGroup,
  autoGroupChains?: AutoGroupChains
): string[] {
  return Object.keys(usableGroup).filter(
    (group) =>
      group !== FILTER_ALL &&
      !EXCLUDED_GROUPS.includes(group) &&
      !isAutoGroupName(group, autoGroupChains)
  )
}

export function getAvailableGroups(
  model: PricingModel,
  usableGroup: PricingUsableGroup,
  autoGroupChains?: AutoGroupChains
): string[] {
  const modelEnableGroups = Array.isArray(model.enable_groups)
    ? model.enable_groups
    : []

  const groups = getSelectableGroups(usableGroup, autoGroupChains)
  return modelEnableGroups.includes(FILTER_ALL)
    ? groups
    : groups.filter((group) => modelEnableGroups.includes(group))
}

/**
 * Read a configured group ratio while preserving valid zero ratios.
 */
export function getConfiguredGroupRatio(
  groupRatio: Record<string, number>,
  group: string
): number {
  const ratio = groupRatio[group]
  return typeof ratio === 'number' && Number.isFinite(ratio) ? ratio : 1
}

/** Keep both quotes on the selected group, or the group with the lowest available price. */
export function getDisplayGroup(
  model: PricingModel,
  selectedGroup?: string,
  groups = model.enable_groups ?? []
): string | undefined {
  if (
    selectedGroup &&
    selectedGroup !== FILTER_ALL &&
    groups.includes(selectedGroup)
  ) {
    return selectedGroup
  }
  const ratios = model.group_ratio ?? {}
  let lowest = Infinity
  let lowestWallet = Infinity
  let best: string | undefined
  for (const group of groups) {
    const wallet = getConfiguredGroupRatio(ratios, group)
    const member = model.membership_group_ratio?.[group]
    const rate = member !== undefined && member < wallet ? member : wallet
    // The catalog and estimator can receive the same groups in different orders.
    // Break ties by wallet cost, then by stable group ID.
    if (
      rate < lowest ||
      (rate === lowest &&
        (wallet < lowestWallet ||
          (wallet === lowestWallet && best !== undefined && group < best)))
    ) {
      lowest = rate
      lowestWallet = wallet
      best = group
    }
  }
  return best
}

export function getDisplayGroupRatio(
  model: PricingModel,
  selectedGroup?: string
): number {
  const group = getDisplayGroup(model, selectedGroup)
  return group ? getConfiguredGroupRatio(model.group_ratio ?? {}, group) : 1
}

/** Only show a second quote if membership actually beats the wallet. */
export function getMemberPricing(
  model: PricingModel,
  selectedGroup?: string
): PricingModel | undefined {
  const rates = model.membership_group_ratio
  if (!rates || isPricingExplicitlyUnconfigured(model)) return
  const group = getDisplayGroup(model, selectedGroup)
  if (
    group &&
    rates[group] < getConfiguredGroupRatio(model.group_ratio ?? {}, group)
  ) {
    return { ...model, enable_groups: [group], group_ratio: rates }
  }
}

/** A tenant can sell different models in the same group at different rates. */
export function getGroupRatioLabels(
  models: PricingModel[],
  ratios: Record<string, number>
): Record<string, string> {
  const ranges = new Map<string, [number, number]>()
  for (const model of models) {
    for (const group of model.enable_groups ?? []) {
      const ratio = model.group_ratio?.[group] ?? ratios[group]
      if (!Number.isFinite(ratio)) continue
      const [min, max] = ranges.get(group) ?? [ratio, ratio]
      ranges.set(group, [Math.min(min, ratio), Math.max(max, ratio)])
    }
  }
  for (const [group, ratio] of Object.entries(ratios)) {
    if (!ranges.has(group) && Number.isFinite(ratio)) {
      ranges.set(group, [ratio, ratio])
    }
  }
  return Object.fromEntries(
    Array.from(ranges, ([group, [min, max]]) => [
      group,
      min === max ? `x${min}` : `x${min}–${max}`,
    ])
  )
}

/**
 * Replace model placeholder in endpoint path
 */
export function replaceModelInPath(path: string, modelName: string): string {
  return path.replaceAll('{model}', modelName)
}

/**
 * Check if model is token-based pricing
 */
export function isTokenBasedModel(model: PricingModel): boolean {
  return model.quota_type === QUOTA_TYPE_VALUES.TOKEN
}

/**
 * Return true only when the backend explicitly marks pricing as unavailable.
 * Older pricing responses omit this field and remain compatible with the
 * legacy ratio based display.
 */
export function isPricingExplicitlyUnconfigured(model: PricingModel): boolean {
  return model.pricing_configured === false
}

const TOKEN_FORMAT = new Intl.NumberFormat(undefined, {
  maximumFractionDigits: 1,
})

export function formatCatalogTokenCount(tokens: number): string {
  if (!Number.isFinite(tokens) || tokens <= 0) return ''
  if (tokens >= 1_000_000) {
    return `${TOKEN_FORMAT.format(tokens / 1_000_000)}M`
  }
  if (tokens >= 1_000) {
    return `${TOKEN_FORMAT.format(tokens / 1_000)}K`
  }
  return TOKEN_FORMAT.format(tokens)
}

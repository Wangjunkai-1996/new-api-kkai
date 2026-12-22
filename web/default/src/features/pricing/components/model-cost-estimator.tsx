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
import { Calculator } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import type { AutoGroupChains } from '@/lib/auto-groups'
import {
  resolveGroupDisplayName,
  type GroupDisplayNameMap,
} from '@/lib/group-display'
import { useSystemConfigStore } from '@/stores/system-config-store'

import {
  formatTaskUsageUnitPrice,
  hasTaskUsageSchema,
} from '../lib/dynamic-price'
import {
  getAvailableGroups,
  getConfiguredGroupRatio,
  getDisplayGroup,
  getMemberPricing,
  isPricingExplicitlyUnconfigured,
  isTokenBasedModel,
} from '../lib/model-helpers'
import { calculateTokenPrice, stripTrailingZeros } from '../lib/price'
import type { PricingModel, PricingUsableGroup } from '../types'

export interface ModelCostEstimatorProps {
  model: PricingModel
  groupRatio: Record<string, number>
  usableGroup: PricingUsableGroup
  selectedGroup?: string
  onGroupChange?: (group: string) => void
  autoGroupChains?: AutoGroupChains
  groupDisplayNames?: GroupDisplayNameMap
  priceRate: number
  usdExchangeRate: number
  showRechargePrice: boolean
}

export function ModelCostEstimator(props: ModelCostEstimatorProps) {
  const { t } = useTranslation()
  useSystemConfigStore((state) => state.config.currency)
  const [inputK, setInputK] = useState(50)
  const [outputK, setOutputK] = useState(10)
  const [cacheHitPct, setCacheHitPct] = useState(0)

  const groups = useMemo(
    () =>
      getAvailableGroups(props.model, props.usableGroup, props.autoGroupChains),
    [props.model, props.usableGroup, props.autoGroupChains]
  )
  const [selectedGroup, setSelectedGroup] = useState<string>()
  const ratios = props.model.group_ratio ?? props.groupRatio
  const model = { ...props.model, group_ratio: ratios }
  const effectiveGroup = getDisplayGroup(
    model,
    selectedGroup ?? props.selectedGroup,
    groups
  )

  if (
    !effectiveGroup ||
    !isTokenBasedModel(model) ||
    isPricingExplicitlyUnconfigured(model) ||
    hasTaskUsageSchema(model) ||
    model.billing_mode === 'tiered_expr' ||
    model.image_pricing_policy ||
    model.billing_plugin_variants?.length
  ) {
    return null
  }

  const hasCachePricing =
    props.model.cache_ratio !== undefined &&
    props.model.cache_ratio !== null &&
    Number.isFinite(Number(props.model.cache_ratio))

  const cacheFraction = hasCachePricing ? cacheHitPct / 100 : 0
  const input = calculateTokenPrice(model, 'input', 1)
  const cached = hasCachePricing
    ? calculateTokenPrice(model, 'cache', 1)
    : input
  const output = calculateTokenPrice(model, 'output', 1)
  const baseCost =
    (inputK / 1000) * ((1 - cacheFraction) * input + cacheFraction * cached) +
    (outputK / 1000) * output
  if (!Number.isFinite(baseCost)) return null

  const member = getMemberPricing(model, effectiveGroup)
  const quotes = [
    {
      label: t('Wallet price'),
      ratio: getConfiguredGroupRatio(ratios, effectiveGroup),
    },
  ]
  if (member?.group_ratio) {
    quotes.unshift({
      label: t('Membership quota price'),
      ratio: getConfiguredGroupRatio(member.group_ratio, effectiveGroup),
    })
  }

  return (
    <section
      aria-label={t('Cost Estimator')}
      className='kkai-pricing-estimator space-y-3.5 rounded-xl p-3 sm:p-4'
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='text-muted-foreground inline-flex items-center gap-1.5 text-xs font-semibold tracking-wider uppercase'>
          <Calculator aria-hidden className='size-3.5 text-sky-500' />
          {t('Cost Estimator')}
        </h3>
        {groups.length > 1 && (
          <div className='flex min-w-0 flex-wrap items-center gap-1'>
            {groups.map((group) => (
              <button
                key={group}
                type='button'
                aria-pressed={effectiveGroup === group}
                onClick={() => (props.onGroupChange ?? setSelectedGroup)(group)}
                className='kkai-pricing-chip min-h-7 max-w-full cursor-pointer rounded-full px-2.5 py-1 text-xs font-medium [overflow-wrap:anywhere]'
              >
                {resolveGroupDisplayName(group, props.groupDisplayNames)}
              </button>
            ))}
          </div>
        )}
      </div>

      <div className='grid grid-cols-1 gap-3 sm:grid-cols-2'>
        <label className='flex flex-col gap-1.5 text-xs'>
          <span className='flex items-center justify-between'>
            <span className='text-muted-foreground'>{t('Input tokens')}</span>
            <span className='font-mono font-semibold tabular-nums'>
              {inputK}K
            </span>
          </span>
          <input
            type='range'
            min={1}
            max={500}
            step={1}
            aria-valuetext={String(inputK * 1000)}
            value={inputK}
            onChange={(event) => setInputK(Number(event.target.value))}
            className='w-full cursor-pointer accent-[var(--kp-cyan)]'
          />
        </label>

        <label className='flex flex-col gap-1.5 text-xs'>
          <span className='flex items-center justify-between'>
            <span className='text-muted-foreground'>{t('Output tokens')}</span>
            <span className='font-mono font-semibold tabular-nums'>
              {outputK}K
            </span>
          </span>
          <input
            type='range'
            min={0}
            max={128}
            step={1}
            aria-valuetext={String(outputK * 1000)}
            value={outputK}
            onChange={(event) => setOutputK(Number(event.target.value))}
            className='w-full cursor-pointer accent-[var(--kp-cyan)]'
          />
        </label>

        {hasCachePricing && (
          <label className='flex flex-col gap-1.5 text-xs sm:col-span-2'>
            <span className='flex items-center justify-between'>
              <span className='text-muted-foreground'>
                {t('Cache hit rate')}
              </span>
              <span className='font-mono font-semibold text-[var(--kp-live)] tabular-nums'>
                {cacheHitPct}%
              </span>
            </span>
            <input
              type='range'
              min={0}
              max={90}
              step={5}
              aria-valuetext={`${cacheHitPct}%`}
              value={cacheHitPct}
              onChange={(event) => setCacheHitPct(Number(event.target.value))}
              className='w-full cursor-pointer accent-[var(--kp-live)]'
            />
          </label>
        )}
      </div>

      <div className='kkai-pricing-estimator-result flex flex-wrap items-center justify-between gap-2 rounded-lg px-3 py-2.5'>
        <div className='min-w-0'>
          <div className='text-foreground text-xs font-semibold'>
            {props.showRechargePrice
              ? t('Estimated recharge cost')
              : t('Estimated standard cost')}
          </div>
          <div className='text-muted-foreground mt-0.5 text-[11px]'>
            {t('Calculated from real group ratios and site exchange rate')}
          </div>
        </div>
        <div
          aria-live='polite'
          className='grid min-w-0 gap-1 [overflow-wrap:anywhere]'
        >
          {quotes.map(({ label, ratio }) => (
            <div
              key={label}
              className='flex flex-wrap items-baseline justify-between gap-x-3'
            >
              <span className='text-muted-foreground text-xs'>{label}</span>
              <span className='kkai-pricing-accent-price font-mono text-xl font-bold tabular-nums'>
                {stripTrailingZeros(
                  formatTaskUsageUnitPrice(baseCost, {
                    tokenUnit: 'M',
                    groupRatioMultiplier: ratio,
                    priceRate: props.priceRate,
                    usdExchangeRate: props.usdExchangeRate,
                    showRechargePrice: props.showRechargePrice,
                  })
                )}
              </span>
            </div>
          ))}
        </div>
      </div>
    </section>
  )
}

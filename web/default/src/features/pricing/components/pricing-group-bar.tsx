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
import { Layers } from 'lucide-react'
import { memo } from 'react'
import { useTranslation } from 'react-i18next'

import {
  resolveGroupDisplayName,
  type GroupDisplayNameMap,
} from '@/lib/group-display'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { FILTER_ALL } from '../constants'
import { formatTaskUsageUnitPrice } from '../lib/dynamic-price'
import { stripTrailingZeros } from '../lib/price'

export interface PricingGroupBarProps {
  groups: string[]
  groupFilter: string
  onGroupChange: (group: string) => void
  groupDisplayNames?: GroupDisplayNameMap
  groupRatioLabels?: Record<string, string>
  priceRate?: number
  usdExchangeRate?: number
  showRechargePrice: boolean
}

export const PricingGroupBar = memo(function PricingGroupBar(
  props: PricingGroupBarProps
) {
  const { t } = useTranslation()
  const currency = useSystemConfigStore((state) => state.config.currency)

  if (props.groups.length < 2) {
    return null
  }

  return (
    <section
      aria-label={t('Pricing group multiplier')}
      className='kkai-pricing-panel kkai-pricing-group-bar mb-6 flex flex-wrap items-center justify-between gap-3 rounded-xl border px-4 py-3'
    >
      <div className='flex min-w-0 flex-wrap items-center gap-2'>
        <span className='text-muted-foreground inline-flex items-center gap-1.5 text-xs font-semibold'>
          <Layers aria-hidden className='size-3.5 shrink-0' />
          {t('Active Group')}
        </span>

        <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
          <button
            type='button'
            aria-pressed={props.groupFilter === FILTER_ALL}
            onClick={() => props.onGroupChange(FILTER_ALL)}
            className={cn(
              'kkai-pricing-chip inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-full px-3 text-xs font-medium',
              props.groupFilter === FILTER_ALL
                ? 'font-semibold'
                : 'text-muted-foreground hover:text-foreground'
            )}
          >
            {t('All Groups')}
          </button>

          {props.groups.map((group) => {
            const active = props.groupFilter === group
            const ratioLabel = props.groupRatioLabels?.[group]
            const displayName = resolveGroupDisplayName(
              group,
              props.groupDisplayNames
            )
            return (
              <button
                key={group}
                type='button'
                aria-pressed={active}
                onClick={() => props.onGroupChange(active ? FILTER_ALL : group)}
                className={cn(
                  'kkai-pricing-chip inline-flex h-7 max-w-full cursor-pointer items-center gap-1.5 rounded-full px-3 text-xs font-medium',
                  active
                    ? 'font-semibold'
                    : 'text-muted-foreground hover:text-foreground'
                )}
                title={displayName}
              >
                <span className='max-w-36 truncate'>{displayName}</span>
                {ratioLabel && (
                  <span className='kkai-pricing-ratio-tag rounded-full px-1.5 py-0.5 font-mono text-[10.5px] font-semibold tabular-nums'>
                    {ratioLabel}
                  </span>
                )}
              </button>
            )
          })}
        </div>
      </div>

      <div className='text-muted-foreground flex flex-wrap items-center gap-2 text-xs'>
        <span className='kkai-pricing-live-pill inline-flex items-center rounded-full px-2.5 py-0.5 font-medium'>
          {props.showRechargePrice ? t('Recharge price') : t('Standard price')}
        </span>
        {props.showRechargePrice &&
          props.priceRate &&
          currency.quotaDisplayType !== 'TOKENS' && (
            <span className='font-mono tabular-nums'>
              {stripTrailingZeros(
                formatTaskUsageUnitPrice(1, {
                  tokenUnit: 'M',
                  showRechargePrice: true,
                  priceRate: props.priceRate,
                  usdExchangeRate: props.usdExchangeRate,
                })
              )}{' '}
              / $1
            </span>
          )}
        {props.groupFilter === FILTER_ALL && (
          <span>{t('Lowest available price per model')}</span>
        )}
      </div>
    </section>
  )
})

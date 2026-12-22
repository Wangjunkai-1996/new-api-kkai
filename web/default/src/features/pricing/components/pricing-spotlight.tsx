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
import { ChevronRight, Sparkles } from 'lucide-react'
import { memo, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { getLobeIcon } from '@/lib/lobe-icon'

import { formatCatalogTokenCount } from '../lib/model-helpers'
import type { ModelOrder, PricingModel, TokenUnit } from '../types'
import { ModelCardPrices } from './model-card'

export interface PricingSpotlightProps {
  models: PricingModel[]
  modelOrder?: ModelOrder
  onModelClick: (modelName: string) => void
  priceRate?: number
  usdExchangeRate?: number
  tokenUnit?: TokenUnit
  showRechargePrice?: boolean
  selectedGroup?: string
}

const SPOTLIGHT_LIMIT = 4

export const PricingSpotlight = memo(function PricingSpotlight(
  props: PricingSpotlightProps
) {
  const { t } = useTranslation()

  const spotlightModels = useMemo(() => {
    if (props.models.length < SPOTLIGHT_LIMIT) return []
    const byName = new Map(props.models.map((m) => [m.model_name, m]))
    const ordered: PricingModel[] = []
    const seen = new Set<string>()
    const preferredNames = [
      ...(props.modelOrder?.recommended ?? []),
      ...(props.modelOrder?.requests ?? []),
    ]
    for (const name of preferredNames) {
      if (ordered.length >= SPOTLIGHT_LIMIT) break
      if (seen.has(name)) continue
      const match = byName.get(name)
      if (match) {
        seen.add(name)
        ordered.push(match)
      }
    }
    for (const model of props.models) {
      if (ordered.length >= SPOTLIGHT_LIMIT) break
      if (seen.has(model.model_name)) continue
      seen.add(model.model_name)
      ordered.push(model)
    }
    return ordered
  }, [props.models, props.modelOrder])

  if (spotlightModels.length === 0) {
    return null
  }

  return (
    <section aria-label={t('Featured Models')} className='mb-6'>
      <div className='mb-3 flex items-center justify-between gap-2'>
        <h2 className='text-muted-foreground inline-flex items-center gap-1.5 text-xs font-semibold tracking-wider uppercase'>
          <Sparkles aria-hidden className='size-3.5 text-sky-500' />
          {t('Featured Models')}
        </h2>
        <span className='text-muted-foreground/70 hidden text-xs sm:inline'>
          {t('Click any model to inspect group pricing and API examples')}
        </span>
      </div>

      <div className='grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4'>
        {spotlightModels.map((rawModel) => {
          const iconKey = rawModel.icon || rawModel.vendor_icon
          const icon = iconKey ? getLobeIcon(iconKey, 20) : null
          const context = formatCatalogTokenCount(rawModel.context_length ?? 0)
          const initial = rawModel.model_name?.charAt(0).toUpperCase() || '?'

          return (
            <button
              key={rawModel.model_name}
              type='button'
              onClick={() => props.onModelClick(rawModel.model_name)}
              className='kkai-pricing-spotlight group flex min-w-0 cursor-pointer flex-col gap-1.5 rounded-2xl border px-4 py-3 text-left'
            >
              <div className='flex w-full min-w-0 items-center gap-2.5'>
                <div
                  aria-hidden
                  className='kkai-pricing-icon-box flex size-8 shrink-0 items-center justify-center rounded-lg'
                >
                  {icon || (
                    <span className='text-muted-foreground text-xs font-bold'>
                      {initial}
                    </span>
                  )}
                </div>
                <div className='min-w-0 flex-1'>
                  <div
                    className='truncate font-mono text-sm font-semibold'
                    title={rawModel.model_name}
                  >
                    {rawModel.model_name}
                  </div>
                  {rawModel.vendor_name && (
                    <div className='text-muted-foreground truncate text-xs'>
                      {rawModel.vendor_name}
                      {context && (
                        <span className='font-mono' title={t('Context')}>
                          {' '}
                          · {context}
                        </span>
                      )}
                    </div>
                  )}
                </div>
                <ChevronRight
                  aria-hidden
                  className='text-muted-foreground/60 size-4 shrink-0 transition-transform group-hover:translate-x-0.5'
                />
              </div>

              {rawModel.description && (
                <p className='text-muted-foreground line-clamp-1 w-full text-xs break-words'>
                  {rawModel.description}
                </p>
              )}

              <div className='kkai-pricing-accent-price mt-auto flex w-full min-w-0 flex-col gap-1.5 border-t border-dashed border-[var(--kp-line)] pt-1.5 text-xs'>
                <ModelCardPrices
                  compact
                  model={rawModel}
                  priceRate={props.priceRate}
                  usdExchangeRate={props.usdExchangeRate}
                  tokenUnit={props.tokenUnit}
                  selectedGroup={props.selectedGroup}
                  showRechargePrice={props.showRechargePrice}
                />
              </div>
            </button>
          )
        })}
      </div>
    </section>
  )
})

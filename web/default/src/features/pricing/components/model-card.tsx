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
import { Box, ChevronRight } from 'lucide-react'
import { memo, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardFooter, CardHeader } from '@/components/ui/card'
import {
  resolveGroupDisplayName,
  type GroupDisplayNameMap,
} from '@/lib/group-display'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
import {
  getCardExamplePrice,
  getDynamicDisplayGroupRatio,
  getDynamicPriceUnitLabelKey,
  getDynamicPricingSummary,
  isPerSecondTaskModel,
  isUnconfiguredTaskUsageModel,
} from '../lib/dynamic-price'
import { parseTags } from '../lib/filters'
import {
  formatCatalogTokenCount,
  getDisplayGroup,
  getMemberPricing,
  isPricingExplicitlyUnconfigured,
  isTokenBasedModel,
} from '../lib/model-helpers'
import { withBasePricing } from '../lib/plugin-pricing'
import { formatPrice, formatRequestPrice } from '../lib/price'
import { taskPriceLabel, taskUsageUnitLabel } from '../lib/task-price-display'
import type { PricingModel, PriceType, TokenUnit } from '../types'
import { ImageResolutionPrices } from './image-resolution-prices'
import { ModelBillingModeBadge } from './model-billing-mode-badge'
import { ModelPerfBadge, type ModelPerfBadgeData } from './model-perf-badge'

export interface ModelCardProps {
  model: PricingModel
  onClick: (modelName: string) => void
  priceRate?: number
  usdExchangeRate?: number
  tokenUnit?: TokenUnit
  showRechargePrice?: boolean
  selectedGroup?: string
  groupDisplayNames?: GroupDisplayNameMap
  perf?: ModelPerfBadgeData
}

type CardPricesProps = Omit<
  ModelCardProps,
  'onClick' | 'perf' | 'groupDisplayNames'
> & {
  compact?: boolean
}

function CardPrice(props: CardPricesProps) {
  const { t, i18n } = useTranslation()
  const tokenUnit = props.tokenUnit ?? DEFAULT_TOKEN_UNIT
  const priceRate = props.priceRate ?? 1
  const usdExchangeRate = props.usdExchangeRate ?? 1
  const showRechargePrice = props.showRechargePrice ?? false
  // Prices summarise the model-level price when ordinary requests pay it.
  const model = useMemo(() => withBasePricing(props.model), [props.model])
  const isTokenBased = isTokenBasedModel(model)
  const isPricingUnconfigured = isPricingExplicitlyUnconfigured(model)
  const tokenUnitLabel = tokenUnit === 'K' ? '1K' : '1M'
  const isUnconfiguredTaskUsage = isUnconfiguredTaskUsageModel(model)
  const billingTime = useBillingTime(model.billing_expr)
  const currency = useSystemConfigStore((state) => state.config.currency)
  const dynamicPriceOptions = useMemo(
    () => ({
      now: billingTime === undefined ? undefined : new Date(billingTime),
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
      groupRatioMultiplier: getDynamicDisplayGroupRatio(
        model,
        props.selectedGroup
      ),
    }),
    [
      model,
      props.selectedGroup,
      billingTime,
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
    ]
  )
  const dynamicSummary = useMemo(
    () => getDynamicPricingSummary(model, dynamicPriceOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicPriceOptions, currency]
  )
  const cardExamplePrice = useMemo(
    () => getCardExamplePrice(model, dynamicPriceOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicPriceOptions, currency]
  )
  let priceSummary: ReactNode
  if (props.model.image_pricing_policy) {
    priceSummary = (
      <ImageResolutionPrices
        {...props}
        className='col-span-full grid grid-cols-[repeat(auto-fit,minmax(65px,1fr))] gap-2'
      />
    )
  } else if (isPricingUnconfigured) {
    priceSummary = (
      <span className='text-muted-foreground col-span-full'>
        {t('Unset price')}
      </span>
    )
  } else if (dynamicSummary) {
    const cacheReadEntries = dynamicSummary.secondaryEntries.filter(
      (entry) => entry.field === 'cacheReadPrice' && entry.unit === 'token'
    )
    if (dynamicSummary.isSpecialExpression) {
      priceSummary = (
        <span className='col-span-full text-xs'>
          {t('Special billing expression')}
        </span>
      )
    } else if (
      dynamicSummary.primaryEntries.length > 0 ||
      cacheReadEntries.length > 0
    ) {
      priceSummary = (
        <>
          {[
            dynamicSummary.primaryEntries.slice(
              0,
              dynamicSummary.providerCount ? 2 : undefined
            ),
            props.compact && dynamicSummary.primaryEntries.length
              ? []
              : cacheReadEntries,
          ]
            .flat()
            .map((entry) => {
              const unitLabelKey = getDynamicPriceUnitLabelKey(entry)
              const unitLabel = taskUsageUnitLabel(
                entry,
                i18n.language,
                unitLabelKey ? t(unitLabelKey) : tokenUnitLabel
              )
              let label: ReactNode = null
              if (entry.labelKind !== 'schema') {
                label = t(entry.shortLabel)
              } else {
                label = taskPriceLabel(
                  entry.description,
                  entry.shortLabel,
                  i18n.language
                )
              }
              return (
                <div
                  key={entry.key}
                  className={cn(
                    'flex min-w-0 flex-col gap-1',
                    dynamicSummary.isTaskUsage && 'col-span-full'
                  )}
                >
                  {label && (
                    <span className='text-muted-foreground text-xs break-words whitespace-normal'>
                      {label}
                    </span>
                  )}
                  <span
                    data-price={entry.field}
                    className='flex flex-wrap items-baseline gap-x-1 font-mono text-sm font-semibold [overflow-wrap:anywhere] tabular-nums'
                  >
                    <span>{entry.formattedRange ?? entry.formatted}</span>
                    <span className='text-muted-foreground text-xs font-normal whitespace-nowrap'>
                      {' '}
                      / {unitLabel}
                    </span>
                  </span>
                </div>
              )
            })}
          {dynamicSummary.isTimePricing && (
            <span className='text-muted-foreground col-span-full text-xs'>
              {t('Current period price')}
            </span>
          )}
          {dynamicSummary.isMixedBilling && (
            <span className='text-muted-foreground col-span-full text-xs'>
              {t('Token or per-call pricing')}
            </span>
          )}
          {cardExamplePrice && (
            <span className='text-muted-foreground col-span-full text-xs break-words'>
              {cardExamplePrice.label} ≈ {cardExamplePrice.formatted}
            </span>
          )}
          {dynamicSummary.isTaskUsage &&
            dynamicSummary.tierCount > 1 &&
            dynamicSummary.tier?.label &&
            !dynamicSummary.primaryEntries.some(
              (entry) => entry.formattedRange
            ) && (
              <span className='text-muted-foreground col-span-full text-xs break-words'>
                ({dynamicSummary.tier.label})
              </span>
            )}
        </>
      )
    } else {
      priceSummary = (
        <span className='text-muted-foreground col-span-full'>
          {dynamicSummary.hasUnconfiguredProviders
            ? t('Usage-based billing · price not configured')
            : t('Dynamic Pricing')}
        </span>
      )
    }
  } else if (isUnconfiguredTaskUsage) {
    priceSummary = (
      <span className='text-muted-foreground col-span-full'>
        {t('Usage-based billing · price not configured')}
      </span>
    )
  } else if (isTokenBased) {
    const prices: { type: PriceType; label: string }[] = [
      { type: 'input', label: t('Input') },
      { type: 'output', label: t('Output') },
      ...(!props.compact && model.cache_ratio != null
        ? [{ type: 'cache' as const, label: t('Cached') }]
        : []),
    ]
    priceSummary = prices.map((price) => (
      <div
        key={price.type}
        className={cn(
          'min-w-0 items-baseline gap-x-1 gap-y-0.5',
          props.compact
            ? 'flex flex-wrap'
            : 'grid grid-cols-[auto_auto] justify-start'
        )}
      >
        <span className='text-muted-foreground row-start-1 text-xs [overflow-wrap:anywhere]'>
          {price.label}
        </span>
        <span
          data-price={price.type}
          className='col-span-full row-start-2 font-mono text-sm font-semibold [overflow-wrap:anywhere] tabular-nums'
        >
          {formatPrice(
            model,
            price.type,
            tokenUnit,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            props.selectedGroup
          )}
        </span>
        <span className='text-muted-foreground col-start-2 row-start-1 font-mono text-[11px] whitespace-nowrap'>
          {' '}
          / {tokenUnitLabel}
        </span>
      </div>
    ))
  } else {
    priceSummary = (
      <div className='col-span-full flex min-w-0 flex-col gap-1'>
        <span className='kkai-pricing-accent-price font-mono text-sm font-semibold [overflow-wrap:anywhere] tabular-nums'>
          {formatRequestPrice(
            model,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            props.selectedGroup
          )}
          <span className='text-muted-foreground text-xs font-normal'>
            {' '}
            / {t(isPerSecondTaskModel(props.model) ? 'second' : 'request')}
          </span>
        </span>
      </div>
    )
  }

  return (
    <>
      {dynamicSummary?.providerCount && (
        <span className='text-muted-foreground text-xs break-words'>
          {t('{{count}} providers', {
            count: dynamicSummary.providerCount,
          })}
          {dynamicSummary.hasUnconfiguredProviders &&
            ` · ${t('Not configured for some providers')}`}
        </span>
      )}
      <div className='grid grid-cols-[repeat(auto-fit,minmax(min(100%,78px),1fr))] gap-x-2 gap-y-2'>
        {priceSummary}
      </div>
    </>
  )
}

export function ModelCardPrices(props: CardPricesProps) {
  const { t } = useTranslation()
  const member = getMemberPricing(props.model, props.selectedGroup)
  if (!member || isUnconfiguredTaskUsageModel(withBasePricing(props.model))) {
    return <CardPrice {...props} />
  }
  return (
    <>
      <span className='text-primary text-xs font-medium'>
        {t('Membership quota price')}
      </span>
      <CardPrice {...props} model={member} />
      <span className='text-muted-foreground border-border/50 border-t pt-2 text-xs'>
        {t('Wallet price')}
      </span>
      <CardPrice {...props} />
    </>
  )
}

export const ModelCard = memo(function ModelCard(props: ModelCardProps) {
  const { t } = useTranslation()
  const tags = parseTags(props.model.tags)
  const context = formatCatalogTokenCount(props.model.context_length ?? 0)
  const groups = props.model.enable_groups ?? []
  const displayGroup = getDisplayGroup(props.model, props.selectedGroup)
  const orderedGroups =
    displayGroup && groups[0] !== displayGroup
      ? [displayGroup, ...groups.filter((group) => group !== displayGroup)]
      : groups
  const groupLabels = orderedGroups.map((group) =>
    resolveGroupDisplayName(group, props.groupDisplayNames)
  )
  const endpoints = props.model.supported_endpoint_types || []
  const modelIconKey = props.model.icon || props.model.vendor_icon
  const modelIcon = modelIconKey ? getLobeIcon(modelIconKey, 22) : null

  return (
    <Card className='kkai-pricing-card h-full min-w-0 gap-2 rounded-2xl border pt-3.5 ring-0'>
      <CardHeader className='flex flex-row items-start gap-3'>
        <div
          aria-hidden
          className='kkai-pricing-icon-box flex size-9 shrink-0 items-center justify-center rounded-[10px]'
        >
          {modelIcon || <Box className='text-muted-foreground size-4' />}
        </div>
        <div className='min-w-0 flex-1'>
          <h3
            className='line-clamp-2 font-mono text-[14.5px] leading-snug font-semibold [overflow-wrap:anywhere]'
            title={props.model.model_name}
          >
            <button
              type='button'
              onClick={() => props.onClick(props.model.model_name || '')}
              className='max-w-full cursor-pointer text-left transition-colors hover:text-sky-600 dark:hover:text-sky-400'
            >
              {props.model.model_name}
            </button>
          </h3>
          {props.model.vendor_name && (
            <p
              className='text-muted-foreground truncate text-xs'
              title={props.model.vendor_name}
            >
              {props.model.vendor_name}
              {context && (
                <span className='font-mono' title={t('Context')}>
                  {' '}
                  · {context}
                </span>
              )}
            </p>
          )}
        </div>
        <CopyButton
          value={props.model.model_name}
          tooltip={t('Copy model name')}
          className='size-7 rounded-lg'
          iconClassName='size-3.5'
        />
      </CardHeader>
      <CardContent className='flex min-w-0 flex-1 flex-col gap-2'>
        <p className='text-muted-foreground line-clamp-2 text-[13px] leading-[1.45] break-words'>
          {props.model.description || t('No description available.')}
        </p>
        <div
          role='group'
          aria-label={t('Pricing')}
          className='mt-auto min-w-0 space-y-2'
        >
          <div className='flex min-w-0 items-center gap-1.5'>
            <ModelBillingModeBadge
              model={props.model}
              appearance='caption'
              className='max-w-full shrink-0 rounded border border-[var(--kp-line)] bg-[var(--kp-chip-bg)] px-1.5 py-0.5 text-[11px]'
            />
            {tags.length > 0 && (
              <div
                role='group'
                aria-label={t('Tags')}
                className='text-muted-foreground flex min-w-0 items-center gap-1 text-[11px]'
              >
                <span
                  className='truncate rounded bg-[var(--kp-chip-bg)] px-1.5 py-0.5'
                  title={tags.join(', ')}
                >
                  {tags.slice(0, 2).join(', ')}
                </span>
                {tags.length > 2 && (
                  <span className='shrink-0' title={tags.slice(2).join(', ')}>
                    +{tags.length - 2}
                  </span>
                )}
              </div>
            )}
          </div>
          <div className='kkai-pricing-well flex min-w-0 flex-col gap-1.5 rounded-[10px] px-2.5 py-2'>
            <ModelCardPrices {...props} />
          </div>
        </div>
        {(groups.length > 0 || endpoints.length > 0) && (
          <dl
            className={cn(
              'grid min-w-0 grid-cols-2 gap-2 text-[11px]',
              (groups.length === 0 || endpoints.length === 0) && 'grid-cols-1'
            )}
          >
            {groups.length > 0 && (
              <div className='flex min-w-0 items-baseline gap-1.5'>
                <dt className='text-muted-foreground shrink-0'>
                  {t('Groups')}
                </dt>
                <dd className='flex min-w-0 items-baseline gap-1'>
                  <span className='truncate' title={groupLabels.join(', ')}>
                    {groupLabels[0]}
                  </span>
                  {groups.length > 1 && (
                    <span
                      className='text-muted-foreground shrink-0'
                      title={groupLabels.slice(1).join(', ')}
                    >
                      +{groups.length - 1}
                    </span>
                  )}
                </dd>
              </div>
            )}
            {endpoints.length > 0 && (
              <div className='flex min-w-0 items-baseline gap-1.5'>
                <dt className='text-muted-foreground shrink-0'>
                  {t('Endpoints')}
                </dt>
                <dd className='flex min-w-0 items-baseline gap-1'>
                  <span className='truncate' title={endpoints.join(', ')}>
                    {endpoints.slice(0, 2).join(', ')}
                  </span>
                  {endpoints.length > 2 && (
                    <span
                      className='text-muted-foreground shrink-0'
                      title={endpoints.slice(2).join(', ')}
                    >
                      +{endpoints.length - 2}
                    </span>
                  )}
                </dd>
              </div>
            )}
          </dl>
        )}
      </CardContent>
      <CardFooter className='mt-auto border-0 bg-transparent pt-0 pb-3'>
        <ModelPerfBadge
          perf={props.perf}
          className='border-t border-[var(--kp-line)] pt-1.5'
        >
          <Button
            variant='ghost'
            size='sm'
            className='shrink-0 gap-0.5 px-1 text-xs text-[var(--kp-cyan)] hover:text-[var(--kp-chip-active-ink)]'
            onClick={() => props.onClick(props.model.model_name || '')}
          >
            {t('Details')}
            <ChevronRight aria-hidden className='size-3.5' />
          </Button>
        </ModelPerfBadge>
      </CardFooter>
    </Card>
  )
})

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
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuota } from '@/lib/format'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'

import {
  canPurchaseMembership,
  formatMembershipPrice,
  membershipCarry,
  isMembershipTierQuote,
  membershipEmblems,
} from '../lib'
import type {
  MembershipAccount,
  MembershipPlanGroup,
  MembershipTier,
} from '../types'
import { RatioValue } from './ratio-price'

export function MembershipTierCard(props: {
  tier: MembershipTier
  groups?: MembershipPlanGroup[]
  account?: MembershipAccount | null
  salesEnabled: boolean
  onPurchase: (tier: MembershipTier) => void
}) {
  const { t, i18n } = useTranslation()
  const carry = membershipCarry(props.tier, props.account)
  const quotes = (props.groups ?? []).flatMap((group) => {
    const quote = group.tier_quotes?.[props.tier.id]
    return isMembershipTierQuote(quote) &&
      Number.isFinite(group.wallet_ratio) &&
      group.wallet_ratio >= 0
      ? [{ group, quote }]
      : []
  })
  const best = quotes.reduce(
    (best, item) => Math.max(best, item.quote.savings),
    0
  )
  const featured =
    props.tier.eligibility?.action === 'upgrade' ||
    (props.tier.style === 'diamond' &&
      props.tier.eligibility?.action === 'purchase')
  const renewal = props.tier.eligibility?.action === 'renew'
  const current = renewal || props.tier.eligibility?.action === 'current'
  let actionLabel = t('Choose membership')
  if (renewal) actionLabel = t('Renew membership')
  else if (current) actionLabel = t('Current membership')
  else if (props.tier.eligibility?.action === 'upgrade') {
    actionLabel = t('Upgrade membership')
  } else if (!canPurchaseMembership(props.tier, props.salesEnabled)) {
    actionLabel = t('Currently unavailable')
  }

  const reasons: Record<string, string> = {
    downgrade_not_available: t(
      'Downgrades are not available during an active membership.'
    ),
    sales_closed: t('Membership sales are currently closed.'),
    payment_unavailable: t('No payment method is available for this tier.'),
  }
  const reason = reasons[props.tier.eligibility?.reason ?? '']
  const carries = renewal || props.tier.eligibility?.action === 'upgrade'
  return (
    <article
      data-style={props.tier.style}
      aria-current={current || undefined}
      className='membership-plan membership-panel group flex min-w-0 flex-col p-5'
    >
      <div className='grid grid-cols-[2.75rem_minmax(0,1fr)_minmax(0,max-content)] items-center gap-x-2 sm:block'>
        <div className='contents sm:flex sm:min-h-12 sm:items-start sm:justify-between sm:gap-3 @3xl/content:@max-5xl/content:min-h-22'>
          <div className='order-2 flex min-w-0 flex-wrap items-center gap-x-2 sm:order-1'>
            <h2 className='text-sm font-semibold sm:text-base'>
              {props.tier.name}
            </h2>
            {best > 0 && (
              <span className='plan-saving'>
                {t('Save up to {{percent}}', {
                  percent: new Intl.NumberFormat(toIntlLocale(i18n.language), {
                    style: 'percent',
                    maximumFractionDigits: 2,
                  }).format(best),
                })}
              </span>
            )}
            <p className='text-muted-foreground mt-1 w-full text-xs'>
              {current
                ? t('Current membership')
                : t('Prepaid calls, member pricing')}
            </p>
          </div>
          <img
            src={membershipEmblems[props.tier.style]}
            width={60}
            height={60}
            alt=''
            aria-hidden='true'
            className='order-1 size-11 shrink-0 object-contain motion-safe:transition-transform motion-safe:duration-200 motion-safe:group-hover:-translate-y-0.5 motion-safe:group-hover:scale-110 motion-safe:group-hover:-rotate-3 sm:order-2 sm:size-15'
          />
        </div>
        <div className='order-3 min-w-0 text-right sm:mt-3 sm:flex sm:flex-wrap sm:items-baseline sm:gap-x-2 sm:text-left @3xl/content:@max-5xl/content:block'>
          <span className='font-mono text-[22px] leading-tight font-semibold break-all tabular-nums sm:text-[28px]'>
            {formatMembershipPrice(
              props.tier.price_minor,
              props.tier.currency,
              i18n.language
            )}
          </span>
          <p className='text-muted-foreground mt-1 text-xs'>
            {t('One-time payment')} · {t('30 days')}
          </p>
        </div>
      </div>
      <dl className='plan-quota mt-4 space-y-2 rounded-lg p-3 text-xs'>
        <div className='flex items-start justify-between gap-3'>
          <dt className='text-muted-foreground'>{t('Included site quota')}</dt>
          <dd className='text-sm font-semibold tabular-nums'>
            {formatQuota(props.tier.quota)}
          </dd>
        </div>
        {carries ? (
          <div className='flex justify-between gap-2 text-emerald-700 dark:text-emerald-300'>
            <dt>{t('Estimated total with carryover')}</dt>
            <dd>{formatQuota(props.tier.quota + carry)}</dd>
          </div>
        ) : (
          <div className='text-muted-foreground'>
            <dt className='sr-only'>{t('Group discounts')}</dt>
            <dd>{t('Existing lower price retained')}</dd>
          </div>
        )}
      </dl>
      {quotes.length > 0 && (
        <div className='my-3 space-y-2 text-xs'>
          <h3 className='text-muted-foreground'>{t('Group discounts')}</h3>
          {quotes.slice(0, 3).map(({ group, quote }) => {
            const icon =
              group.models?.[0]?.vendor_icon || group.models?.[0]?.icon
            return (
              <div className='flex items-center gap-1.5' key={group.group_key}>
                {icon && getLobeIcon(icon, 14)}
                <span className='min-w-0 flex-1 [overflow-wrap:anywhere]'>
                  {group.display_name || group.group_key}
                </span>
                <span
                  className={cn(
                    'text-muted-foreground',
                    quote.savings > 0 && 'line-through'
                  )}
                >
                  <RatioValue value={group.wallet_ratio} />
                </span>
                <span aria-hidden='true'>→</span>
                <strong>
                  <RatioValue value={quote.membership_ratio} />
                </strong>
              </div>
            )
          })}
        </div>
      )}
      <div className='mt-auto grid grid-cols-[minmax(0,1fr)_auto] items-end gap-2 pt-2.5 sm:block'>
        {reason && (
          <p className='text-muted-foreground min-w-0 text-xs sm:mb-2'>
            {reason}
          </p>
        )}
        <div className={cn(!reason && 'col-span-full')}>
          <Button
            className={cn(
              'h-auto min-h-9 w-full min-w-0 px-3 py-2 text-xs whitespace-normal sm:text-sm',
              featured && 'plan-primary'
            )}
            variant={featured ? 'default' : 'outline'}
            disabled={!canPurchaseMembership(props.tier, props.salesEnabled)}
            onClick={() => props.onPurchase(props.tier)}
          >
            {actionLabel}
          </Button>
        </div>
      </div>
    </article>
  )
}

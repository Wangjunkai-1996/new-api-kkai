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
import { Link } from '@tanstack/react-router'
import { ArrowRight, Crown } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { useMembership } from '@/features/membership/hooks'
import {
  availableMembershipQuota,
  hasMembershipBenefits,
  isMembershipTierQuote,
} from '@/features/membership/lib'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuota } from '@/lib/format'
import { formatDate } from '@/lib/time'

export function MembershipOverviewPanel(props: { hidden: boolean }) {
  const { t, i18n } = useTranslation()
  const { self, catalog, now } = useMembership()
  const info = self.data
  const offers = catalog.data
  if (
    info?.runtime_enabled === false ||
    offers?.runtime_enabled === false ||
    offers?.schema_ready === false
  ) {
    return null
  }
  if (!info || !offers) {
    if (self.isError || catalog.isError) {
      return (
        <div className='surface empty-zone'>
          <p>{t('Failed to load membership')}</p>
          <button
            className='btn-line'
            type='button'
            onClick={() => {
              if (self.isError) void self.refetch()
              if (catalog.isError) void catalog.refetch()
            }}
          >
            {t('Retry')}
          </button>
        </div>
      )
    }
    return (
      <div className='surface empty-zone soft' role='status'>
        {t('Loading')}
      </div>
    )
  }
  const account = info.account
  const active = !!account && hasMembershipBenefits(account, now)
  const tier = active ? info.tier : null
  const tiers = (offers.tiers ?? []).filter((item) => item.enabled)
  if (
    !active &&
    !info.pending_order &&
    (!offers.sales_enabled || !tiers.length)
  ) {
    return null
  }
  const remaining = active ? availableMembershipQuota(account) : 0
  const percent = active
    ? Math.round((100 * remaining) / account.amount_total)
    : 0
  const discounts = active
    ? (info.discounts ?? []).filter((group) => group.enabled && group.published)
    : (offers.group_quotes ?? []).flatMap((group) => {
        const best = tiers
          .map((item) => group.tier_quotes?.[item.id])
          .filter(isMembershipTierQuote)
          .sort((a, b) => b.savings - a.savings)[0]
        return best && best.savings > 0 ? [{ ...group, ...best }] : []
      })
  const rows = discounts
    .filter(
      (group) =>
        Number.isFinite(group.wallet_ratio) &&
        group.wallet_ratio > 0 &&
        Number.isFinite(group.membership_ratio) &&
        group.membership_ratio >= 0
    )
    .slice(0, 3)
  const amount = (value: number) => (props.hidden ? '••••' : formatQuota(value))
  const ratio = new Intl.NumberFormat(toIntlLocale(i18n.language), {
    minimumFractionDigits: 2,
    maximumFractionDigits: 6,
  })
  let action = t('View membership plans')
  if (active) {
    action = offers.sales_enabled
      ? t('Renew or upgrade')
      : t('Membership center')
  }
  const showOrders = active || !!info.pending_order
  return (
    <section className={`surface member-panel style-${tier?.style ?? 'none'}`}>
      <header className='member-head'>
        <div>
          <h3 className='tier-name'>
            <Crown size={16} aria-hidden />
            {tier?.name || t('Membership benefits')}
            <span
              className='rounded px-1.5 py-0.5 text-[11px] font-semibold'
              style={{
                background: active ? 'var(--live-soft)' : 'var(--gold-soft)',
                color: active ? 'var(--live)' : 'var(--gold)',
              }}
            >
              {active ? t('Active') : t('Not subscribed')}
            </span>
          </h3>
          <p className='mt-1 text-xs leading-relaxed text-[var(--subtle)]'>
            {active
              ? t('Expires {{date}} · {{days}} days left', {
                  date: formatDate(account.expires_at),
                  days: Math.ceil((account.expires_at - now) / 86400),
                })
              : t(
                  'Use your existing API keys with membership credits and discounted group rates.'
                )}
          </p>
        </div>
      </header>
      {active && (
        <div className='member-quota-block'>
          <div className='pair text-xs text-[var(--subtle)]'>
            {t('Remaining membership credits')}
            <span className='mono text-[13.5px]'>
              <strong className='text-[var(--gold)]'>
                {amount(remaining)}
              </strong>{' '}
              / {amount(account.amount_total)}
            </span>
          </div>
          <div
            className='meter-track'
            role='meter'
            aria-label={t('Remaining membership credits')}
            aria-valuenow={percent}
            aria-valuemin={0}
            aria-valuemax={100}
          >
            <div className='meter-fill' style={{ width: `${percent}%` }} />
          </div>
          <div className='pair soft mt-1.5'>
            <span>
              {t('Used')} {amount(account.amount_used)} · {t('Reserved')}{' '}
              {amount(account.amount_reserved)}
            </span>
            <span className='mono text-[var(--live)]'>
              {t('{{percent}}% remaining', { percent })}
            </span>
          </div>
        </div>
      )}
      <div className='discount-table'>
        <div className='pair soft pb-1'>
          <span>
            {active
              ? t('Active group rates')
              : t('Best available membership rates')}
          </span>
          {showOrders && (
            <Link
              className='link inline-flex items-center gap-1'
              to='/membership/ratios'
            >
              {t('Compare rates')}
              <ArrowRight size={12} />
            </Link>
          )}
        </div>
        {!rows.length && <p className='soft py-3'>{t('No data available')}</p>}
        {rows.map((group) => {
          const savings = Math.round(
            (1 - group.membership_ratio / group.wallet_ratio) * 100
          )
          return (
            <div className='discount-line' key={group.group_key}>
              <span className='font-medium'>
                {group.display_name || group.group_key}
              </span>
              <span className='mono inline-flex flex-wrap items-center gap-2'>
                <s className='soft'>{`×${ratio.format(group.wallet_ratio)}`}</s>
                <strong className='text-[var(--gold)]'>{`×${ratio.format(group.membership_ratio)}`}</strong>
                {savings > 0 && (
                  <strong className='text-[11px] text-[var(--live)]'>
                    −{savings}%
                  </strong>
                )}
              </span>
            </div>
          )
        })}
      </div>
      <footer className='member-foot'>
        <Link className='btn-solid flex-1' to='/membership'>
          {action}
        </Link>
        {showOrders ? (
          <Link
            className='btn-line'
            to='/membership'
            search={{ view: 'orders' }}
          >
            {t('Membership orders')}
          </Link>
        ) : (
          <Link className='btn-line' to='/membership/ratios'>
            {t('Compare rates')}
          </Link>
        )}
      </footer>
    </section>
  )
}

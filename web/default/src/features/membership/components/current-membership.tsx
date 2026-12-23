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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { AccountVault } from '@/components/account-vault'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuota } from '@/lib/format'

import {
  availableMembershipQuota,
  hasMembershipBenefits,
  membershipEmblems,
} from '../lib'
import type { MembershipSelf } from '../types'

export function CurrentMembership(props: {
  membership: MembershipSelf
  now: number
  footer?: ReactNode
}) {
  const { t, i18n } = useTranslation()
  const account = props.membership.account
  const tier = props.membership.tier
  const active = hasMembershipBenefits(account, props.now)
  const available = availableMembershipQuota(account)
  const daysRemaining = account
    ? Math.ceil((account.expires_at - props.now) / 86_400)
    : 0
  let label = t('Expired')
  if (active) label = t('Active')
  else if (
    account?.status === 'exhausted' ||
    (account?.status === 'active' &&
      account.expires_at > props.now &&
      account.amount_used >= account.amount_total)
  ) {
    label = t('Quota exhausted')
  } else if (account?.status === 'cancelled') label = t('Cancelled')

  return (
    <AccountVault
      label={t('My membership')}
      style={tier?.style ?? 'gold'}
      footer={props.footer}
      side={
        <div className='credential-seal'>
          <div className='credential-dial'>
            <img src={membershipEmblems[tier?.style ?? 'gold']} alt='' />
          </div>
          {tier && <span>KKAI · {tier.name}</span>}
        </div>
      }
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <span className='vault-serial'>
          KKAI PRIVATE MEMBER{' '}
          {tier && (
            <>
              {' '}
              · TIER {String(tier.rank).padStart(2, '0')} · {tier.style}
            </>
          )}
        </span>
        {account && (
          <div className={active ? 'vault-active' : 'text-xs'}>
            <span>{label}</span>
            {active && (
              <> · {t('{{count}} days remaining', { count: daysRemaining })}</>
            )}
          </div>
        )}
      </div>
      <h2 className='mt-3 text-xl font-semibold'>
        {account ? (tier?.name ?? account.tier_id) : t('Membership center')}
      </h2>
      {active && account ? (
        <>
          <p className='text-muted-foreground mt-3 text-xs'>
            {t('Available now')}{' '}
            <span className='ms-1'>
              ({t('Included quota')} {formatQuota(account.amount_total)})
            </span>
          </p>
          <p className='vault-amount'>{formatQuota(available)}</p>
          <div className='credential-meter' aria-hidden='true'>
            <span style={{ flexGrow: account.amount_used }} />
            <span style={{ flexGrow: account.amount_reserved }} />
            <span style={{ flexGrow: available }} />
          </div>
          <dl className='vault-metrics'>
            <div>
              <dt className='text-muted-foreground text-xs'>{t('Used')}</dt>
              <dd className='mt-1 font-medium tabular-nums'>
                {formatQuota(account.amount_used)}
              </dd>
            </div>
            <div className='border-l border-current/10 pl-4'>
              <dt className='text-muted-foreground text-xs'>
                {t('Reserved by requests')}
              </dt>
              <dd className='mt-1 font-medium tabular-nums'>
                {formatQuota(account.amount_reserved)}
              </dd>
            </div>
            <div className='col-span-2 flex flex-wrap items-baseline gap-x-2 sm:col-span-1 sm:block sm:border-l sm:border-current/10 sm:pl-4'>
              <dt className='text-muted-foreground text-xs'>
                {t('Expires at')}
              </dt>
              <dd className='mt-1 font-medium tabular-nums'>
                {new Date(account.expires_at * 1000).toLocaleString(
                  toIntlLocale(i18n.language)
                )}
              </dd>
            </div>
          </dl>
        </>
      ) : (
        <div className='my-5 max-w-lg text-sm'>
          <p className='text-muted-foreground mb-5'>
            {account
              ? t(
                  'Membership discounts have ended. Requests continue using your wallet at your existing group price.'
                )
              : t(
                  'Choose a membership to prepay quota and receive group discounts.'
                )}
          </p>
          <a
            className='inline-block rounded-lg bg-slate-950 px-4 py-2 font-medium text-white dark:bg-white dark:text-slate-950'
            href='#membership-plans'
          >
            {t('Membership plans')}
          </a>
        </div>
      )}
    </AccountVault>
  )
}

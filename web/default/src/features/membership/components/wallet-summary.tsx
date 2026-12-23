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
import { ArrowUpRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { formatQuota } from '@/lib/format'

import { useMembership } from '../hooks'
import {
  availableMembershipQuota,
  hasMembershipBenefits,
  membershipEmblems,
} from '../lib'

export function MembershipWalletSummary() {
  const { t } = useTranslation()
  const { self, catalog, now } = useMembership()
  if (
    self.isPending ||
    self.isError ||
    catalog.isError ||
    catalog.data?.runtime_enabled === false ||
    self.data?.runtime_enabled === false
  ) {
    return null
  }
  const account = self.data?.account
  const active = hasMembershipBenefits(account, now)
  const tier = self.data?.tier
  return (
    <section className='wallet-membership'>
      <div className='flex w-full flex-wrap items-center gap-2'>
        <img
          width='44'
          height='44'
          alt=''
          src={membershipEmblems[tier?.style ?? 'gold']}
        />
        <h2 className='min-w-0 flex-1 basis-20 text-sm font-semibold [overflow-wrap:anywhere]'>
          {active && account
            ? (tier?.name ?? account.tier_id)
            : t('Membership center')}
        </h2>
        {active && account && (
          <span className='vault-active'>
            {t('{{count}} days remaining', {
              count: Math.ceil((account.expires_at - now) / 86400),
            })}
          </span>
        )}
      </div>
      <div className='bg-background text-muted-foreground w-full rounded-[9px] border p-3 text-xs leading-relaxed'>
        {active && account ? (
          <>
            <div className='mb-1 flex flex-wrap justify-between gap-1'>
              {t('Available now')}
              <strong className='font-mono text-sky-800 dark:text-sky-200'>
                {formatQuota(availableMembershipQuota(account))}
              </strong>
            </div>
            {t(
              'Membership pays first. If insufficient, your wallet covers the whole request.'
            )}
          </>
        ) : (
          t('View membership plans and your current benefits.')
        )}
      </div>
      <Button
        variant='outline'
        nativeButton={false}
        className='h-9 w-full justify-between rounded-[8px] bg-transparent text-xs dark:border-slate-700 dark:text-white dark:hover:bg-slate-800'
        render={<Link to='/membership' />}
      >
        {t('View membership')}
        <ArrowUpRight className='size-3.5' aria-hidden='true' />
      </Button>
    </section>
  )
}

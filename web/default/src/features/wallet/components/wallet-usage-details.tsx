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
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuota } from '@/lib/format'

import type { useWalletUsageOverview } from '../hooks/use-wallet-usage-overview'
import { WalletRequestError } from './wallet-request-error'

export function WalletUsageDetails(props: {
  usage: ReturnType<typeof useWalletUsageOverview>
  showActions?: boolean
}) {
  const { t, i18n } = useTranslation()
  const usage = props.usage
  if (!usage.enabled) return null
  const snapshot = usage.snapshot
  const readAt = snapshot ? new Date(snapshot.as_of * 1000) : undefined

  return (
    <div
      className='wallet-usage flex w-full flex-wrap items-center gap-x-5 gap-y-1 text-xs'
      aria-busy={usage.refreshing && !!snapshot}
    >
      {usage.loading && (
        <p role='status' className='text-muted-foreground'>
          {t('Loading wallet usage details...')}
        </p>
      )}
      {snapshot && (
        <>
          <dl className='flex flex-wrap items-center gap-x-5 gap-y-1'>
            {snapshot.member_wallet_reserved_count > 0 && (
              <div className='wallet-holds'>
                <dt className='text-muted-foreground'>
                  {t('Wallet holds from membership requests')}
                </dt>
                <dd className='font-medium break-all tabular-nums'>
                  {t('{{amount}} · {{count}} pending', {
                    amount: formatQuota(snapshot.member_wallet_reserved_quota),
                    count: snapshot.member_wallet_reserved_count,
                  })}
                </dd>
                <dd className='text-muted-foreground text-xs'>
                  {t(
                    'Requests are being processed or reviewed. Unused credits return to your wallet after settlement.'
                  )}
                </dd>
              </div>
            )}
            <div className='flex flex-wrap items-baseline gap-2'>
              <dt className='text-muted-foreground'>
                {t('Wallet charges from membership requests')}
              </dt>
              <dd className='font-medium break-all tabular-nums'>
                {formatQuota(snapshot.member_wallet_settled_today_quota)}
              </dd>
              <dd className='text-muted-foreground text-xs'>
                {t('{{date}} in Beijing time', {
                  date: new Date(
                    `${snapshot.settlement_day}T00:00:00Z`
                  ).toLocaleDateString(toIntlLocale(i18n.language), {
                    timeZone: 'UTC',
                  }),
                })}
              </dd>
            </div>
          </dl>
          {props.showActions && (
            <Link
              to='/usage-logs/$section'
              params={{ section: 'common' }}
              search={{ billing_source: 'wallet' }}
              className='inline-block underline underline-offset-4'
            >
              {t('View wallet usage')}
            </Link>
          )}
        </>
      )}
      {readAt && (
        <p className='text-muted-foreground text-xs'>
          {t('Last updated:')}{' '}
          <time dateTime={readAt.toISOString()}>
            {t('{{date}} in Beijing time', {
              date: readAt.toLocaleString(toIntlLocale(i18n.language), {
                timeZone: snapshot?.settlement_timezone,
              }),
            })}
          </time>
        </p>
      )}
      {props.showActions && snapshot && !usage.error && (
        <Button
          variant='link'
          size='sm'
          className='h-auto px-0'
          onClick={usage.refresh}
          disabled={usage.refreshing}
        >
          {t('Refresh wallet usage')}
        </Button>
      )}
      {usage.error && (
        <WalletRequestError
          error={usage.error}
          errorUpdatedAt={usage.errorUpdatedAt}
          onRetry={usage.refresh}
          retryDisabled={usage.refreshing}
          message={
            snapshot
              ? t(
                  'Wallet usage could not be refreshed. The displayed amounts may be out of date.'
                )
              : t('Wallet usage details are temporarily unavailable.')
          }
        />
      )}
    </div>
  )
}

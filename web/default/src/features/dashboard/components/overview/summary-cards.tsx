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
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Eye, EyeOff } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { getInvoiceSummary, invoiceKey } from '@/features/invoice/api'
import { formatInvoiceMoney } from '@/features/invoice/lib/format'
import type { UserWalletData } from '@/features/wallet/types'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatQuota } from '@/lib/format'
import { getCurrentHost } from '@/lib/host-scope'
import { getChartBucketStart } from '@/lib/time'
import { useAuthStore } from '@/stores/auth-store'

import { overviewUsageOptions } from './overview-usage'

const SUMMARY_SPARKLINE_BUCKETS = 12

function getRunwayDays(
  remainQuota: number,
  recentUsage: number
): number | null {
  if (remainQuota <= 0 || recentUsage <= 0) return null
  const days = remainQuota / recentUsage
  if (!Number.isFinite(days)) return null
  return days
}

export function SummaryCards(props: {
  balance?: UserWalletData
  hidden?: boolean
  onToggle?: () => void
  wallet?: boolean
  invoices?: boolean
  logs?: boolean
  children?: ReactNode
}) {
  const { t, i18n } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const invoice = useQuery({
    queryKey: [...invoiceKey(user?.id), 'summary'],
    queryFn: getInvoiceSummary,
    enabled: Boolean(props.invoices && user),
    staleTime: 60_000,
    retry: false,
    meta: { errorToast: false },
  })
  const remainQuota = Number(props.balance?.quota ?? user?.quota ?? 0)
  const usedQuota = Number(props.balance?.used_quota ?? user?.used_quota ?? 0)
  const requestCount = Number(
    props.balance?.request_count ?? user?.request_count ?? 0
  )

  const usageTrendQuery = useQuery({
    ...overviewUsageOptions({
      userId: user?.id ?? 0,
      role: user?.role ?? 0,
      host: getCurrentHost(),
      isAdmin: false,
      rangeSelection: 1,
    }),
    enabled: Boolean(user),
    refetchInterval: () => 60_000 - (Date.now() % 60_000),
    refetchOnWindowFocus: 'always',
  })

  const available = usageTrendQuery.isSuccess
  const snapshot = usageTrendQuery.data
  const recentUsage = snapshot?.stats.totalQuota ?? 0
  const recentRequests = snapshot?.stats.totalCount ?? 0
  const spark = Array<number>(SUMMARY_SPARKLINE_BUCKETS).fill(0)
  let todayUsage = 0
  if (snapshot) {
    const todayStart = getChartBucketStart(snapshot.range.end_timestamp, 'day')
    for (const row of snapshot.rows) {
      const quota = Number(row.quota) || 0
      if (row.created_at >= todayStart) todayUsage += quota
      const index = Math.floor(
        (row.created_at - snapshot.range.start_timestamp) / (2 * 3600)
      )
      spark[index] += quota
    }
  }
  const peak = Math.max(1, ...spark)
  const points = spark
    .map((value, i) =>
      [(i * 72) / (spark.length - 1), 18 - (value * 14) / peak].join(',')
    )
    .join(' ')
  const amount = (value: number) => (props.hidden ? '••••' : formatQuota(value))
  const runwayDays = getRunwayDays(remainQuota, recentUsage)
  const low = remainQuota <= 0 || (runwayDays !== null && runwayDays < 3)
  let runwayDisplay: string
  if (remainQuota <= 0) {
    runwayDisplay = t('Balance depleted')
  } else if (!usageTrendQuery.isSuccess) {
    runwayDisplay = '--'
  } else if (runwayDays !== null) {
    if (runwayDays < 1) {
      runwayDisplay = t('Less than 1 day left')
    } else if (runwayDays > 999) {
      runwayDisplay = `999+ ${t('days')}`
    } else {
      runwayDisplay = `~${formatNumber(Math.floor(runwayDays))} ${t('days')}`
    }
  } else {
    runwayDisplay = t('No recent usage')
  }

  const totals = props.invoices ? invoice.data?.totals : undefined
  return (
    <section className='surface ledger-panel'>
      <h3 className='sr-only'>{t('Usage at a glance')}</h3>
      <div className='ledger-head'>
        <div>
          <div className='kicker'>
            {t('Available balance')}
            <span
              className={low ? 'status-inline warn' : 'status-inline'}
              title={t('Estimated from usage in the last 24 hours.')}
            >
              <span className='dot' />
              {available && runwayDays !== null && (
                <span>{low ? t('Low balance') : t('Healthy')} · </span>
              )}
              <span>{runwayDisplay}</span>
            </span>
          </div>
          <div className='balance-row'>
            <strong className='balance-figure'>{amount(remainQuota)}</strong>
            <button
              type='button'
              className='tiny-btn'
              onClick={props.onToggle}
              aria-label={props.hidden ? t('Show amounts') : t('Hide amounts')}
            >
              {props.hidden ? <EyeOff size={14} /> : <Eye size={14} />}
            </button>
          </div>
        </div>
        <div className='head-actions'>
          {props.wallet && (
            <Link className='btn-solid' to='/wallet'>
              {t('Top up now')}
            </Link>
          )}
          {props.invoices && (
            <Link className='btn-line' to='/invoices/new'>
              {t('Request invoice')}
            </Link>
          )}
          {props.logs && (
            <Link className='btn-line' to='/usage-logs'>
              {t('Billing details')}
            </Link>
          )}
        </div>
      </div>
      <div className='kpi-strip'>
        <div
          className='kpi-cell'
          title={t('Usage statistics may be delayed by a few minutes.')}
        >
          <div className='kpi-label'>
            {t('Last 24h spend')}
            {available && (
              <svg width='72' height='20' viewBox='0 0 72 20' aria-hidden>
                <polyline
                  points={points}
                  fill='none'
                  stroke='var(--cyan)'
                  strokeWidth='1.6'
                  strokeLinecap='round'
                  strokeLinejoin='round'
                />
              </svg>
            )}
          </div>
          <strong className='kpi-val'>
            {available ? amount(recentUsage) : '--'}
          </strong>
          <div className='kpi-sub' title={t('Since 00:00 (UTC+8)')}>
            {usageTrendQuery.isError && t('Failed to load usage statistics')}
            {available && (
              <>
                <span>{t("Today's usage")}</span> ·{' '}
                <span>{amount(todayUsage)}</span>
              </>
            )}
          </div>
        </div>
        <div className='kpi-cell'>
          <span className='kpi-label'>{t('Total consumed')}</span>
          <strong className='kpi-val'>{amount(usedQuota)}</strong>
          <span className='kpi-sub'>
            {totals?.length ? (
              <>
                {t('Invoiceable balance')}{' '}
                {props.hidden
                  ? '••••'
                  : totals
                      .map((total) =>
                        formatInvoiceMoney(
                          total.amount_minor,
                          total.currency,
                          total.currency_exponent,
                          toIntlLocale(i18n.language)
                        )
                      )
                      .join(' / ')}
              </>
            ) : (
              t('Historical Usage')
            )}
          </span>
        </div>
        <div className='kpi-cell'>
          <span className='kpi-label'>{t('Cumulative requests')}</span>
          <strong className='kpi-val'>{formatNumber(requestCount)}</strong>
          <span className='kpi-sub'>
            {t('Last 24 hours')} ·{' '}
            {available ? formatNumber(recentRequests) : '--'}
          </span>
        </div>
      </div>
      {props.children}
    </section>
  )
}

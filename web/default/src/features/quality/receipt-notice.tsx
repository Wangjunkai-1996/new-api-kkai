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
import { ChevronRight, Settings, ShieldCheck } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'

import { useReceipt } from './api'
import { amount } from './format'
import { useLabels } from './hooks'
import { useAmountsHidden } from './receipt-preferences'
import { noticeSearch, type Notice, type Overview } from './schema'

export function ReceiptNoticeCard({
  unread,
  latest,
  close,
}: {
  unread: number
  latest?: Notice
  close: () => void
}) {
  const { t } = useTranslation()
  const label = useLabels()
  const hidden = useAmountsHidden()
  const settings = useIsSidebarModuleVisible('/profile')
  const unreadLatest = latest && latest.revision !== latest.read_revision
  const overview = useReceipt<Overview>('overview', undefined, !!unreadLatest)
  const r = overview.isSuccess ? overview.data.receipt : null
  const summary =
    r &&
    latest &&
    r.id === latest.id &&
    r.revision === latest.revision &&
    r.delivery_day === latest.delivery_day &&
    r.credited_quota === String(latest.credited_quota)
      ? r
      : null
  const money = (value: Notice['credited_quota']) => {
    if (hidden) return '••••'
    if (value == null) return t('Under review')
    const formatted = amount(value, '')
    return formatted ? `+${formatted}` : t('Under review')
  }

  return (
    <section className='mx-4 my-2 space-y-2'>
      {latest && (
        <Link
          to='/usage-logs'
          search={noticeSearch(latest)}
          onClick={close}
          className='block rounded-xl border border-emerald-600/20 bg-linear-to-r from-emerald-400/10 to-sky-400/10 p-3.5 text-sm hover:border-emerald-600/50'
        >
          <div className='flex flex-wrap items-center gap-2 font-semibold'>
            <ShieldCheck size={17} aria-hidden />
            {t('GPT refund credited')}
            {unreadLatest && (
              <span
                className='size-1.5 rounded-full bg-blue-600'
                aria-label={t('Unread')}
              />
            )}
            <bdi className='ms-auto text-[17px] wrap-anywhere text-emerald-800 tabular-nums dark:text-emerald-300'>
              {money(latest.credited_quota)}
            </bdi>
          </div>
          <p className='mt-1 text-xs'>
            {t('Credited on {{day}}', { day: latest.delivery_day })}
            {summary && (
              <>
                {' '}
                · {t('{{count}} requests', { count: summary.credited_count })}
              </>
            )}
          </p>
          {summary && (
            <p className='mt-2 flex flex-wrap gap-x-3 text-xs'>
              {Object.entries(summary.destinations).map(
                ([key, value]) =>
                  value !== '0' && (
                    <span key={key}>
                      {label(key)} <bdi>{money(value)}</bdi>
                    </span>
                  )
              )}
            </p>
          )}
          <span className='text-primary mt-2 flex items-center gap-1 text-xs'>
            {t('View receipt')}
            <ChevronRight size={14} aria-hidden />
          </span>
        </Link>
      )}
      <div className='flex items-center justify-between gap-2 text-sm'>
        <Link
          className='text-primary py-1'
          to='/usage-logs'
          search={{ quality: 'notifications' }}
          onClick={close}
        >
          {t('GPT refunds')}
          {unread > 0 && (
            <>
              {' '}
              · {t('Unread')} {unread}
            </>
          )}
        </Link>
        {settings && (
          <Link
            to='/profile'
            hash='refund-notifications'
            className='p-2'
            aria-label={t('Notification settings')}
            onClick={close}
          >
            <Settings size={16} aria-hidden />
          </Link>
        )}
      </div>
    </section>
  )
}

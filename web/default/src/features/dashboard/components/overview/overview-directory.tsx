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
import {
  Activity,
  ArrowRight,
  Film,
  Images,
  KeyRound,
  Layers,
  MessageSquare,
  Receipt,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { groupStatusQueryOptions } from '@/features/group-status/api'
import { getGroupWindowSuccessRate } from '@/features/group-status/format'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { toIntlLocale } from '@/i18n/languages'

export function OverviewDirectory(props: {
  routes: ReadonlySet<string | undefined>
  contact?: string
  keyCount?: number
}) {
  const { t, i18n } = useTranslation()
  const { copyToClipboard } = useCopyToClipboard()
  const status = useQuery({
    ...groupStatusQueryOptions('24h'),
    enabled: props.routes.has('/group-status'),
    retry: false,
    meta: { errorToast: false },
  })
  let requests = 0
  let successes = 0
  for (const group of status.data?.groups ?? []) {
    const rate = getGroupWindowSuccessRate(group)
    if (rate === null || group.stale) continue
    requests += group.request_count
    successes += (group.request_count * rate) / 100
  }
  const rate = requests
    ? new Intl.NumberFormat(toIntlLocale(i18n.language), {
        style: 'percent',
        maximumFractionDigits: 2,
      }).format(successes / requests)
    : t('View')
  const rows = [
    {
      to: '/keys',
      icon: KeyRound,
      title: t('API keys and failover'),
      sub: t('Configure group order and quota limits'),
      meta:
        props.keyCount == null
          ? t('Manage')
          : t('{{total}} keys', { total: props.keyCount }),
    },
    {
      to: '/image-studio/create',
      icon: Images,
      title: t('imageStudio.title'),
      sub: t('Generate and edit images'),
      meta: t('Open'),
    },
    {
      to: '/video-studio/create',
      icon: Film,
      title: t('videoStudio.title'),
      sub: t('Create videos and track generation tasks'),
      meta: t('Open'),
    },
    {
      to: '/pricing',
      icon: Layers,
      title: t('Model Square'),
      sub: t('Review model rates before scaling traffic'),
      meta: t('Compare rates'),
    },
    {
      to: '/group-status',
      icon: Activity,
      title: t('Group Status'),
      sub: t('Request success rate over the last 24 hours'),
      meta: rate,
    },
    {
      to: '/invoices',
      icon: Receipt,
      title: t('Invoice center'),
      sub: t('Request and track invoices'),
      meta: t('View'),
    },
  ] as const
  return (
    <section className='surface directory-panel' aria-label={t('Quick access')}>
      <header className='panel-bar'>
        <strong className='panel-h2'>{t('Quick access')}</strong>
        {props.routes.has('/usage-guide') && (
          <Link
            className='link inline-flex items-center gap-1'
            to='/usage-guide'
          >
            {t('Usage guide')}
            <ArrowRight size={13} />
          </Link>
        )}
      </header>
      {rows
        .filter((row) => props.routes.has(row.to))
        .map((row) => (
          <Link key={row.to} to={row.to} className='dir-row'>
            <span className='dir-left'>
              <span className='dir-icon'>
                <row.icon size={15} aria-hidden />
              </span>
              <span>
                <strong className='dir-title'>{row.title}</strong>
                <span className='dir-sub'>{row.sub}</span>
              </span>
            </span>
            <span className='mono shrink-0 text-[11.5px] font-semibold text-[var(--subtle)]'>
              {row.meta}
            </span>
          </Link>
        ))}
      {(props.contact || props.routes.has('/requests')) && (
        <footer className='support-row'>
          {props.contact && (
            <>
              <span>
                {t('Contact support')} · <strong>{props.contact}</strong>
              </span>
              <button
                type='button'
                className='tiny-btn'
                onClick={() => void copyToClipboard(props.contact ?? '')}
              >
                {t('Copy')}
              </button>
            </>
          )}
          {props.routes.has('/requests') && (
            <Link
              className='link inline-flex items-center gap-1'
              to='/requests'
            >
              <MessageSquare size={14} />
              {t('My requests')}
            </Link>
          )}
        </footer>
      )}
    </section>
  )
}

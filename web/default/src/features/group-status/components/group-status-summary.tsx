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

import { formatTimestamp } from '@/lib/format'

import indexCard from '../assets/index-card.webp'
import type { GroupStatusCounts, GroupStatusResult } from '../types'

import './header.css'

export function GroupStatusSummary(props: {
  result?: GroupStatusResult
  counts: GroupStatusCounts
  isError: boolean
}) {
  const { t } = useTranslation()
  let tone = 'unknown'
  let overall = t('Group health overview')
  if (props.counts.attention > 0) {
    tone = 'attention'
    overall = t('Groups needing attention: {{total}}', {
      total: props.counts.attention,
    })
  } else if (props.counts.healthy > 0) {
    tone = 'healthy'
    overall = t('Groups are healthy')
  } else if (props.counts.unknown > 0) {
    overall = t('Group status unknown')
  }

  const result = props.result
  let source = t('Live sampling')
  if (!result) source = props.isError ? t('Loading failed') : t('Loading...')
  else if (result.data_source === 'none') source = t('Awaiting traffic')
  else if (!result.redis_available) source = t('Fallback mode · local sampling')
  else if (result.data_source.startsWith('database')) {
    source = t('Database + live sampling')
  }

  const updated = formatTimestamp(result?.generated_at ?? 0)
  return (
    <header className='gs-hero' aria-label={t('Status summary')}>
      <img
        className='gs-hero-art'
        src={indexCard}
        width={926}
        height={724}
        alt=''
      />
      <div className='gs-hero-copy'>
        <p className='gs-hero-kicker'>
          <i aria-hidden='true' data-tone={tone} />
          {t('Console')} <span aria-hidden='true'>/</span>{' '}
          <span>{overall}</span>
        </p>
        <h1>{t('Group Status')}</h1>
        <p className='gs-hero-snapshot'>
          <strong title={result?.data_source}>{source}</strong>
          {result && updated !== '-' && (
            <>
              <span aria-hidden='true'>·</span>
              <time
                dateTime={new Date(result.generated_at * 1000).toISOString()}
                title={updated}
              >
                {t('Updated {{time}}', { time: updated.slice(-8) })}
              </time>
            </>
          )}
        </p>
      </div>
    </header>
  )
}

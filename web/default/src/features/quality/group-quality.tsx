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
import { ShieldCheck } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { useReceipt } from './api'
import { beijing } from './format'
import { isCovered, type GroupQuality, type QualityProbe } from './schema'

export function GroupQualityBadge({
  quality,
  checked = false,
}: {
  quality?: GroupQuality
  checked?: boolean
}) {
  const { t } = useTranslation()
  if (!quality) return null
  if (quality.coverage_blocked) {
    return (
      <span
        className='text-xs font-medium text-amber-800 dark:text-amber-300'
        title={t('Missing charge coverage')}
      >
        {t('Coverage under review')}
      </span>
    )
  }
  if (!isCovered(quality)) {
    return (
      <span className='text-muted-foreground text-xs'>
        {checked ? t('Checks only') : t('Not monitored')}
      </span>
    )
  }
  return (
    <span className='inline-flex items-center gap-1 rounded-full bg-teal-500/10 px-1.5 py-0.5 text-xs font-medium text-teal-800 dark:text-teal-300'>
      <ShieldCheck aria-hidden='true' className='size-3.5 shrink-0' />
      {quality.mode === 'closing'
        ? t('GPT covered until recovery')
        : t('Full GPT refund')}
    </span>
  )
}

export function ProbeEvidence({ id }: { id: string }) {
  const { t } = useTranslation()
  const { data, isError } = useReceipt<QualityProbe>(
    `probes/${encodeURIComponent(id)}`
  )
  if (isError) {
    return <span role='status'>{t('Check details unavailable')}</span>
  }
  if (!data) return <span role='status'>{t('Loading…')}</span>
  const event = data.event
  let status = t('Monitoring continues')
  if (event?.end_at_ms) status = beijing(event.end_at_ms)
  else if (
    event?.evidence_state === 'gap' ||
    event?.evidence_state === 'review'
  ) {
    status = t('Under review')
  }
  return (
    <div className='grid gap-1 text-xs wrap-anywhere'>
      <span>
        {t('Rule version')} · {data.rule_version} ·{' '}
        {beijing(data.checked_at_ms)} ({t('Beijing time')})
      </span>
      {event && (
        <span>
          {t('Degradation period')} · {beijing(event.start_at_ms)} → {status}
        </span>
      )}
      {data.statement_id && (
        <a
          className='text-primary underline'
          href={`/usage-logs?statement_id=${encodeURIComponent(data.statement_id)}`}
        >
          {t('View my daily statement')}
        </a>
      )}
    </div>
  )
}

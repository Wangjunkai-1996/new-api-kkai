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
import {
  ChevronRight,
  CircleCheck,
  Clock3,
  History,
  ReceiptText,
  ShieldCheck,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { useReceipt } from './api'
import { beijing } from './format'
import { useLabels } from './hooks'
import { OverviewAmount } from './overview-hero'
import type { DetectionWindow, ReadReceipt } from './overview-state'
import { ReceiptQueryError } from './receipt-query-state'
import type { Overview, Page, Statement } from './schema'

export function StatementLink(props: { all?: boolean; statementId?: string }) {
  const { t } = useTranslation()
  return (
    <Link
      className='qo-link'
      to='/usage-logs'
      search={{ quality: 'statements', statement_id: props.statementId }}
    >
      {props.all ? t('All records') : t('GPT refund history')}
      <ChevronRight size={14} aria-hidden />
    </Link>
  )
}

function CoverageLabel() {
  const { t } = useTranslation()
  return <span className='qo-active'>{t('Protected')}</span>
}

function DetectionBar(props: { window?: DetectionWindow }) {
  const { t } = useTranslation()
  const slots = props.window?.slots
  if (!slots) {
    return (
      <Link
        className='qo-link'
        to='/group-status'
        search={{ quality: 'covered' }}
      >
        {t('View group checks')}
        <ChevronRight size={14} aria-hidden />
      </Link>
    )
  }
  const hasGap = slots.some((slot) => slot.gap)
  let summary = hasGap ? t('Incomplete checks') : t('All checks passed')
  if (slots.some((slot) => slot.status === 'degraded')) {
    summary = t('Confirmed degradation')
  } else if (slots.some((slot) => slot.status === 'suspected')) {
    summary = t('Suspected degradation')
  }
  const descriptions = {
    passed: t('Passed'),
    degraded: t('Confirmed degradation'),
    suspected: t('Suspected degradation'),
    unknown: t('Unavailable'),
  }
  return (
    <Link
      className='qo-detection'
      to='/group-status'
      search={{ quality: 'covered' }}
    >
      <span className='qo-line'>
        <span>{t('Checks in the last 60 minutes')}</span>
        <span data-ok={slots.every((slot) => slot.status === 'passed')}>
          <span>{summary}</span>
          <ChevronRight size={13} aria-hidden />
        </span>
      </span>
      <span className='qo-trace'>
        {slots.map((slot) => (
          <span key={slot.end} data-status={slot.status} data-gap={slot.gap}>
            <span className='sr-only'>
              {beijing(slot.end).slice(11, 16)} {descriptions[slot.status]}{' '}
              {slot.gap && t('Incomplete checks')}
            </span>
          </span>
        ))}
      </span>
    </Link>
  )
}

type SummaryProps = {
  overview: Overview
  logsVisible: boolean
  groupsVisible: boolean
}

export function ProtectionSummary(
  props: SummaryProps & {
    detection?: DetectionWindow
    compact: boolean
    previous?: ReadReceipt
    onReopen: () => void
    expanded: boolean
    detailsId: string
  }
) {
  const { t } = useTranslation()
  const lifetime = props.overview.lifetime
  const heading = (
    <div className='qo-line'>
      <h3>
        <ShieldCheck size={19} aria-hidden />
        {t('My GPT protection')}
      </h3>
      {props.overview.coverage_active && <CoverageLabel />}
      {props.compact && props.logsVisible && <StatementLink all />}
    </div>
  )
  if (props.compact) {
    return (
      <section className='qo-panel qo-compact'>
        {heading}
        <div className='qo-line'>
          <span>
            {t('Total refunded')}{' '}
            <OverviewAmount value={lifetime.credited_quota} /> ·{' '}
            {t('{{count}} refunded requests', {
              count: lifetime.credited_count,
            })}
          </span>
          {props.groupsVisible && (
            <Link
              className='qo-link'
              to='/group-status'
              search={{ quality: 'covered' }}
            >
              {t('Check history')}
              <ChevronRight size={14} aria-hidden />
            </Link>
          )}
        </div>
        {props.previous && (
          <AcknowledgedBar
            previous={props.previous}
            onReopen={props.onReopen}
            expanded={props.expanded}
            detailsId={props.detailsId}
          />
        )}
      </section>
    )
  }
  return (
    <section className='qo-panel qo-summary'>
      {heading}
      <dl className='qo-pair'>
        <div>
          <dt>{t('Total credits refunded')}</dt>
          <dd>
            <OverviewAmount value={lifetime.credited_quota} />
          </dd>
        </div>
        <div>
          <dt>{t('Total refunded requests')}</dt>
          <dd>
            {lifetime.credited_count.toLocaleString()}
            <small>{t('requests', { count: lifetime.credited_count })}</small>
          </dd>
        </div>
      </dl>
      {props.groupsVisible && <DetectionBar window={props.detection} />}
      <div className='qo-line qo-bottom'>
        {props.detection && (
          <span>
            {t('Last checked {{time}}', {
              time: beijing(props.detection.lastCheck).slice(11, 16),
            })}
          </span>
        )}
        {props.logsVisible && <StatementLink />}
      </div>
    </section>
  )
}

export function AcknowledgedBar(props: {
  previous: ReadReceipt
  onReopen: () => void
  expanded: boolean
  detailsId: string
}) {
  const { t } = useTranslation()
  const { notice, summary } = props.previous
  return (
    <div className='qo-ack'>
      <CircleCheck size={17} aria-hidden />
      <strong>
        {summary
          ? t('{{count}} requests refunded', { count: summary.credited_count })
          : t('Credited on {{day}}', { day: notice.delivery_day })}
      </strong>
      <OverviewAmount value={notice.credited_quota} positive />
      <button
        className='qo-link'
        type='button'
        aria-expanded={props.expanded}
        aria-controls={props.detailsId}
        onClick={props.onReopen}
      >
        {props.expanded ? t('Collapse details') : t('View receipt')}
        <ChevronRight size={14} aria-hidden />
      </button>
    </div>
  )
}

export function RecentStatements() {
  const { t } = useTranslation()
  const label = useLabels()
  const query = useReceipt<Page<Statement>>('statements', {
    p: 1,
    page_size: 3,
  })
  if (query.isError || query.isPaused) {
    return (
      <ReceiptQueryError
        error={query.error}
        retry={() => void query.refetch()}
      />
    )
  }
  if (!query.data?.items?.length) return null
  return (
    <section className='qo-panel qo-recent'>
      <div className='qo-line'>
        <h3>
          <History size={18} aria-hidden />
          {t('Recent refunds')}
          <small>{t('Last 30 days')}</small>
        </h3>
        <StatementLink all />
      </div>
      {query.data.items.slice(0, 3).map((item) => {
        const paid = item.state === 'credited' || item.state === 'partial'
        const pending = item.state === 'pending'
        const Icon = paid ? ReceiptText : Clock3
        let dateLabel = ''
        if (paid && item.last_credited_at_ms) {
          dateLabel = t('Credited at {{time}}', {
            time: beijing(item.last_credited_at_ms).slice(5).replace('-', '/'),
          })
        }
        return (
          <Link
            key={item.statement_id}
            to='/usage-logs'
            search={{ quality: 'statements', statement_id: item.statement_id }}
            className='qo-day'
            data-paid={paid}
          >
            <span className='qo-seal'>
              <Icon size={18} aria-hidden />
            </span>
            <span>
              {item.day}
              <small>
                {label(item.state)}
                {paid &&
                  ` · ${t('{{count}} refunded requests', {
                    count: item.credited_count,
                  })}`}
              </small>
            </span>
            {dateLabel && <span className='qo-date'>{dateLabel}</span>}
            <span className='qo-refund'>
              {paid && <OverviewAmount value={item.refunded_quota} positive />}
              {pending && (
                <>
                  {t('Estimated refund')}{' '}
                  <OverviewAmount value={item.pending_quota} />
                </>
              )}
              {!paid && !pending && t('Pending verification')}
            </span>
            <ChevronRight size={16} aria-hidden />
          </Link>
        )
      })}
    </section>
  )
}

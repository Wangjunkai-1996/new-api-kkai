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
import { BadgeCheck, ChevronRight, Clock3 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { RequestComposeDialog } from '@/features/requests/compose-dialog'
import { useRequestAvailability } from '@/features/requests/use-request-availability'

import { useReceipt } from './api'
import { amount, beijing } from './format'
import { useLabels } from './hooks'
import type { Amount, Charge, QualityProbe, Statement } from './schema'

export function Quota({
  value,
  positive = false,
}: {
  value?: Amount
  positive?: boolean
}) {
  const { t } = useTranslation()
  const display = amount(value, t('Under review'))
  const credit =
    positive && value != null && /^[0-9]*[1-9][0-9]*$/.test(String(value))
  return (
    <bdi
      className='font-semibold tabular-nums'
      title={value != null ? `${String(value)} quota` : undefined}
    >
      {credit && '+'}
      {display}
    </bdi>
  )
}

export function ReceiptState({ state }: { state: string }) {
  const label = useLabels()
  const paid = state === 'credited'
  const Icon = paid ? BadgeCheck : Clock3
  let tone = 'text-amber-800 bg-amber-500/10 dark:text-amber-300'
  if (paid) tone = 'text-emerald-800 bg-emerald-500/10 dark:text-emerald-300'
  if (state === 'excluded') tone = 'text-muted-foreground bg-muted'
  return (
    <span
      className={`inline-flex w-fit items-center gap-1 rounded-full px-2 py-1 text-xs font-medium ${tone}`}
    >
      <Icon className='size-3.5' aria-hidden='true' />
      {label(state)}
    </span>
  )
}

function Summary({ item }: { item: Charge | Statement }) {
  const { t } = useTranslation()
  const label = useLabels()
  const credited = item.state === 'credited' || item.state === 'partial'
  const charge = 'charge_id' in item
  const waiting = item.state === 'pending'
  const unknown = item.state === 'awaiting_charge'
  let total = item.refunded_quota
  let title = t('Refunded amount')
  if (waiting || item.state === 'review' || unknown) {
    title = t('Expected refund')
    total = waiting ? item.pending_quota : null
  }
  const rows: [string, Amount][] = []
  if (charge) {
    rows.push([t('Charged'), unknown ? null : item.charged_quota])
    if (item.other_refunded_quota) {
      rows.push([t('Other refunds'), item.other_refunded_quota])
    }
    rows.push([t('Net cost'), unknown ? null : item.net_quota])
  } else {
    for (const [key, value] of Object.entries(item.destinations ?? {})) {
      if (value != null && String(value) !== '0') rows.push([label(key), value])
    }
  }
  if (
    item.state === 'partial' &&
    item.pending_quota !== null &&
    String(item.pending_quota) !== '0'
  ) {
    rows.push([t('Pending daily settlement'), item.pending_quota])
  }
  return (
    <section className='via-card to-card rounded-2xl border bg-gradient-to-br from-teal-500/5 px-4 py-4 sm:px-5'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='text-sm font-semibold'>
          {charge ? item.model : item.day}
        </h3>
        <ReceiptState state={item.state} />
      </div>
      <div className='mt-3 flex flex-wrap items-end justify-between gap-4'>
        <div className='grid gap-1'>
          <span className='text-muted-foreground text-xs'>{title}</span>
          <span
            className={`text-[28px] leading-tight tracking-tight sm:text-3xl ${credited ? 'text-emerald-700 dark:text-emerald-300' : 'text-foreground'}`}
          >
            <Quota value={total} positive={credited} />
          </span>
        </div>
        <dl className='grid min-w-40 gap-1.5'>
          {rows.map(([name, value]) => (
            <div
              key={name}
              className='flex items-baseline justify-between gap-5'
            >
              <dt className='text-muted-foreground text-xs'>{name}</dt>
              <dd>
                <Quota value={value} />
              </dd>
            </div>
          ))}
        </dl>
      </div>
      {!charge && (
        <div className='text-muted-foreground mt-4 flex flex-wrap gap-x-4 gap-y-2 border-t pt-3 text-xs'>
          <span>
            {t('Credited')} × {item.credited_count}
          </span>
          {item.review_count > 0 && (
            <span className='text-amber-800 dark:text-amber-300'>
              {t('Under review')} × {item.review_count}
            </span>
          )}
          {!!item.due_at_ms && item.state !== 'credited' && (
            <span>
              {t('Scheduled settlement')} · {beijing(item.due_at_ms)}
            </span>
          )}
          {!!item.last_credited_at_ms && (
            <span>
              {t('Last credited')} · {beijing(item.last_credited_at_ms)}
            </span>
          )}
        </div>
      )}
    </section>
  )
}

export function StatementSummary({ item }: { item: Statement }) {
  const { t } = useTranslation()
  return (
    <article className='space-y-3'>
      <Summary item={item} />
      <details className='text-muted-foreground text-xs'>
        <summary className='cursor-pointer py-1'>
          {t('Daily statement')} · {item.statement_id} · v{item.revision}
        </summary>
        {!!item.event_ids?.length && (
          <p>
            {t('Degradation events')} · {item.event_ids.join(', ')}
          </p>
        )}
        {!!item.supplemental_batches?.length && (
          <p>
            {t('Supplemental settlements')} ·{' '}
            {item.supplemental_batches.join(', ')}
          </p>
        )}
      </details>
    </article>
  )
}

function OriginalCheck({ id }: { id: string }) {
  const { t } = useTranslation()
  const { data, isError } = useReceipt<QualityProbe>(
    `probes/${encodeURIComponent(id)}`
  )
  if (isError) {
    return <p role='status'>{t('Check details unavailable')}</p>
  }
  if (!data) return <p role='status'>{t('Loading…')}</p>
  const outcomes: Record<string, string> = {
    degraded: t('Clear degradation'),
    passed: t('Passed'),
    suspected: t('Suspected degradation'),
    wrong: t('Suspected degradation'),
    failed: t('Check failed'),
  }
  return (
    <div className='bg-muted/60 min-w-0 space-y-1 rounded-lg p-3 text-xs'>
      <p className='font-semibold'>
        {beijing(data.checked_at_ms).slice(-8)} ·{' '}
        {outcomes[data.status] ?? t('Unavailable')}
      </p>
      <p className='text-muted-foreground'>
        {data.model} · {data.rule_version}
      </p>
      <p>
        {t('Original answer')} ·{' '}
        <bdi dir='auto'>
          {data.answer || t('No answer was saved for this check.')}
        </bdi>
      </p>
    </div>
  )
}

function ChargeChecks({ event }: { event: NonNullable<Charge['event']> }) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  const pending =
    event.evidence_state === 'gap' || event.evidence_state === 'review'
  let end = t('Monitoring continues')
  if (event.end_at_ms) {
    end = [beijing(event.end_at_ms), t('Recovery confirmed')].join(' · ')
  } else if (pending) end = t('Under review')
  return (
    <div className='space-y-2'>
      <p className='text-xs font-medium'>{t('Degradation period')}</p>
      <p className='tabular-nums'>
        {beijing(event.start_at_ms)} → {end}
      </p>
      {(event.start_probe_id || event.end_probe_id) && (
        <details
          open={expanded}
          onToggle={(e) => setExpanded(e.currentTarget.open)}
        >
          <summary className='text-primary cursor-pointer text-xs'>
            {t('Review the original checks')}
          </summary>
          {expanded && (
            <div className='mt-2 grid gap-2 sm:grid-cols-2'>
              {event.start_probe_id && (
                <OriginalCheck id={event.start_probe_id} />
              )}
              {event.end_probe_id && <OriginalCheck id={event.end_probe_id} />}
            </div>
          )}
        </details>
      )}
    </div>
  )
}

export function ChargeDetail({
  item,
  onStatement,
}: {
  item: Charge
  onStatement: (id: string) => void
}) {
  const { t } = useTranslation()
  const label = useLabels()
  const [compose, setCompose] = useState(false)
  const { available } = useRequestAvailability()
  return (
    <article className='space-y-4'>
      <Summary item={item} />
      <p className='text-sm'>
        {[beijing(item.sent_at_ms), item.group_key, label(item.source)]
          .filter(Boolean)
          .join(' · ')}
      </p>
      {item.reason && (
        <p>
          {t('Reason')} · {label(item.reason)}
        </p>
      )}
      {item.credits?.map((credit) => (
        <div
          key={credit.credit_id}
          className='border-l-2 border-emerald-600 ps-3'
        >
          <p>
            {label(item.source)} → {label(credit.destination)} ·{' '}
            <Quota value={credit.quota} />
          </p>
          <span className='text-muted-foreground text-xs'>
            {beijing(credit.credited_at_ms)} · {credit.credit_id}
          </span>
        </div>
      ))}
      {item.event && <ChargeChecks event={item.event} />}
      <div className='text-muted-foreground space-y-1 border-t pt-3 text-xs'>
        <p>
          {t('Request ID')} · <bdi>{item.request_id}</bdi>
        </p>
        <p>
          {t('Charge ID')} · <bdi>{item.charge_id}</bdi>
        </p>
        {item.event_id && (
          <p>
            {t('Degradation events')} · {item.event_id}
          </p>
        )}
        {item.key_review_reason && (
          <p>
            {t('API key limit restored')} · {t('Under review')}
          </p>
        )}
        {!item.key_review_reason && item.key_restored_quota != null && (
          <p>
            {t('API key limit restored')} ·{' '}
            <Quota value={item.key_restored_quota} />
          </p>
        )}
        <p>
          {t(
            'Pending refunds do not reduce net cost. Restored key limits are not an additional credit.'
          )}
        </p>
      </div>
      <div className='flex flex-wrap gap-2'>
        {item.statement_id && (
          <Button
            variant='outline'
            size='sm'
            onClick={() => item.statement_id && onStatement(item.statement_id)}
          >
            {t('View my daily statement')}
            <ChevronRight aria-hidden='true' />
          </Button>
        )}
        {available && (
          <>
            <Button
              variant='outline'
              size='sm'
              onClick={() => setCompose(true)}
            >
              {t('Contact support')}
            </Button>
            <RequestComposeDialog
              key={item.charge_id}
              reference={{
                request_id: item.request_id,
                charge_id: item.charge_id,
                statement_id: item.statement_id,
              }}
              open={compose}
              onOpenChange={setCompose}
            />
          </>
        )}
      </div>
    </article>
  )
}

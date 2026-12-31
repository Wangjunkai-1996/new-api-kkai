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
import OpenAI from '@lobehub/icons/es/OpenAI/components/Mono'
import { Link } from '@tanstack/react-router'
import {
  BadgeCheck,
  ChevronRight,
  Clock3,
  Copy,
  Crown,
  Wallet,
  CreditCard,
  ArrowLeft,
} from 'lucide-react'
import { lazy, Suspense, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useRequestAvailability } from '@/features/requests/use-request-availability'
import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'

import { useReceipt } from './api'
import { beijing } from './format'

import './receipt.css'
import { useLabels } from './hooks'
import { useReceiptPreferences } from './receipt-preferences'
import { Quota } from './receipt-quota'
import type { Amount, Charge, QualityProbe, Statement } from './schema'

const RequestComposeDialog = lazy(() =>
  import('@/features/requests/compose-dialog').then((m) => ({
    default: m.RequestComposeDialog,
  }))
)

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

function Summary({ item }: { item: Statement }) {
  const { t } = useTranslation()
  const label = useLabels()
  const credited = item.state === 'credited' || item.state === 'partial'
  const waiting = item.state === 'pending'
  const unknown = item.state === 'awaiting_charge'
  let total = item.refunded_quota
  let title = t('Refunded amount')
  if (waiting || item.state === 'review' || unknown) {
    title = t('Estimated refund')
    total = waiting ? item.pending_quota : null
  }
  const rows: [string, Amount][] = []
  for (const [key, value] of Object.entries(item.destinations ?? {})) {
    if (value != null && String(value) !== '0') rows.push([label(key), value])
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
        <h3 className='text-sm font-semibold'>{item.day}</h3>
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
    <div className='qr-probe' data-status={data.status}>
      <p className='font-semibold'>
        {beijing(data.checked_at_ms)} ·{' '}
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

function period(
  event: NonNullable<Charge['event']>,
  sent: number,
  unknown: string,
  ongoing: string
) {
  const start = beijing(event.start_at_ms)
  if (event.evidence_state !== 'ok') return unknown
  if (!event.end_at_ms) return `${start} – ${ongoing}`
  const end = beijing(event.end_at_ms)
  if (event.end_at_ms <= event.start_at_ms) return unknown
  if (start.slice(0, 10) !== end.slice(0, 10)) return `${start} – ${end}`
  const from =
    start.slice(0, 10) === beijing(sent).slice(0, 10) ? start.slice(11) : start
  return `${from} – ${end.slice(11)}`
}

function AllocationIcon({ kind }: { kind: string }) {
  if (kind === 'wallet') return <Wallet size={17} aria-hidden />
  if (kind === 'subscription') return <CreditCard size={17} aria-hidden />
  return <Crown size={17} aria-hidden />
}

type Allocation = NonNullable<Charge['credits']>[number]

function Transaction({
  source,
  credit,
  onNavigate,
}: {
  source: string
  credit: Allocation
  onNavigate?: () => void
}) {
  const { t } = useTranslation()
  const label = useLabels()
  const dest = credit.destination
  const isWallet = dest === 'wallet'
  const visible = useIsSidebarModuleVisible(
    isWallet ? '/wallet' : '/membership'
  )
  const transfer = source === 'membership' && isWallet
  const date = beijing(credit.credited_at_ms)
  const quality_delivery_day = date.slice(0, 10)
  const state = { qualityCreditId: credit.credit_id }
  return (
    <section className='qr-transaction'>
      <div className='qr-transfer'>
        <AllocationIcon kind={source} />
        {label(source)}
        <i aria-hidden />
        {source === dest ? (
          <>
            <BadgeCheck size={17} aria-hidden />
            {isWallet ? t('Balance returned') : t('Quota restored')}
          </>
        ) : (
          <>
            <AllocationIcon kind={dest} />
            {label(dest)}
          </>
        )}
        <strong>
          <Quota value={credit.quota} positive />
        </strong>
      </div>
      {transfer && (
        <p>
          {t('The original membership credit was transferred to your wallet.')}
        </p>
      )}
      <div className='qr-pair'>
        <span>{t('Credited at')}</span>
        <b>{date}</b>
      </div>
      <div className='qr-pair'>
        <span>{t('Credit ID')}</span>
        <bdi>{credit.credit_id}</bdi>
      </div>
      {visible &&
        date !== '—' &&
        (isWallet ? (
          <Link
            className='qr-link'
            to='/wallet'
            state={state}
            search={{
              history_scope: 'self',
              quality: 'credits',
              quality_delivery_day,
            }}
            onClick={onNavigate}
          >
            {t('View wallet credits')}
            <ChevronRight size={16} aria-hidden />
          </Link>
        ) : (
          (dest === 'subscription' || dest === 'membership') && (
            <Link
              className='qr-link'
              to='/membership'
              state={state}
              search={{
                quality: 'credits',
                quality_destination: dest,
                quality_delivery_day,
              }}
              onClick={onNavigate}
            >
              {dest === 'subscription'
                ? t('View subscription credits')
                : t('View membership credits')}
              <ChevronRight size={16} aria-hidden />
            </Link>
          )
        ))}
    </section>
  )
}

function RequestCopy({ value }: { value: string }) {
  const { t } = useTranslation()
  const [result, setResult] = useState('')
  const target = useRef<HTMLElement>(null)
  async function copy() {
    try {
      await navigator.clipboard.writeText(value)
      setResult(t('Copied'))
    } catch {
      if (target.current) {
        window.getSelection()?.selectAllChildren(target.current)
      }
      setResult(t('Select the request ID and copy it manually.'))
    }
  }
  return (
    <>
      <div className='qr-pair'>
        <span>{t('Request ID')}</span>
        <button
          className='qr-link'
          type='button'
          onClick={() => void copy()}
          title={t('Copy request ID')}
        >
          <bdi ref={target}>{value}</bdi>
          <Copy size={14} aria-hidden />
        </button>
      </div>
      {result && <small role='status'>{result}</small>}
    </>
  )
}

function StatementButton({
  id,
  onStatement,
}: {
  id: string
  onStatement: (id: string) => void
}) {
  const { t } = useTranslation()
  const visible = useIsSidebarModuleVisible('/usage-logs/common')
  if (!visible) return null
  return (
    <Button variant='outline' size='sm' onClick={() => onStatement(id)}>
      {t('View my daily statement')}
      <ChevronRight aria-hidden />
    </Button>
  )
}

export function ChargeDetail({
  item,
  onStatement,
  onNavigate,
}: {
  item: Charge
  onStatement: (id: string) => void
  onNavigate?: () => void
}) {
  const { t } = useTranslation()
  const label = useLabels()
  const [compose, setCompose] = useState(false)
  const { available } = useRequestAvailability()
  const { reduceMotion } = useReceiptPreferences()
  const [showChecks, setShowChecks] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)
  const back = useRef<HTMLButtonElement>(null)
  const position = useRef<{ container: HTMLElement; top: number } | null>(null)
  const event = item.event
  useLayoutEffect(() => {
    const previous = position.current
    if (!previous) return
    if (showChecks) {
      previous.container.scrollTop = 0
      back.current?.focus({ preventScroll: true })
    } else {
      previous.container.scrollTop = previous.top
      trigger.current?.focus({ preventScroll: true })
      position.current = null
    }
  }, [showChecks])
  const credited = item.state === 'credited'
  const pending = item.state === 'pending'
  const unknown = item.state === 'awaiting_charge'
  if (showChecks && event) {
    return (
      <article className='qr-detail' data-reduced={reduceMotion}>
        <button
          type='button'
          ref={back}
          className='qr-link'
          onClick={() => setShowChecks(false)}
        >
          <ArrowLeft size={15} aria-hidden />
          {t('Back to receipt')}
        </button>
        <h3 className='mt-4'>{t('Review the original checks')}</h3>
        <div className='qr-evidence'>
          {event.start_probe_id && <OriginalCheck id={event.start_probe_id} />}
          {event.end_probe_id &&
            event.end_probe_id !== event.start_probe_id && (
              <OriginalCheck id={event.end_probe_id} />
            )}
        </div>
      </article>
    )
  }
  return (
    <article className='qr-detail' data-reduced={reduceMotion}>
      <section className='qr-ticket' data-paid={credited}>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h3>
            <OpenAI size={19} aria-hidden />
            {item.model}
          </h3>
          <ReceiptState state={item.state} />
        </div>
        {(credited || pending) && (
          <div className='qr-amount'>
            {credited ? t('Refunded amount') : t('Estimated refund')}
            <strong>
              <Quota
                value={credited ? item.refunded_quota : item.pending_quota}
                positive={credited}
              />
            </strong>
          </div>
        )}
        <div className='qr-tear' />
        <dl>
          <div className='qr-pair'>
            <dt>{t('Charged')}</dt>
            <dd>
              <Quota value={unknown ? null : item.charged_quota} />
            </dd>
          </div>
          {String(item.other_refunded_quota) !== '0' && (
            <div className='qr-pair'>
              <dt>{t('Other refunds')}</dt>
              <dd>
                <Quota value={item.other_refunded_quota} />
              </dd>
            </div>
          )}
          <div className='qr-pair'>
            <dt>{t('Credited')}</dt>
            <dd>
              <Quota value={unknown ? null : item.refunded_quota} positive />
            </dd>
          </div>
          <div className='qr-pair'>
            <dt>{t('Net cost')}</dt>
            <dd>
              <Quota value={unknown ? null : item.net_quota} />
            </dd>
          </div>
        </dl>
      </section>
      {!!item.credits?.length && (
        <section className='qr-block'>
          <h3>{t('Credit destination')}</h3>
          {item.credits.map((credit) => (
            <Transaction
              key={credit.credit_id}
              source={item.source}
              credit={credit}
              onNavigate={onNavigate}
            />
          ))}
        </section>
      )}
      {pending && (
        <section className='qr-block'>
          <h3>{t('Scheduled settlement')}</h3>
          <p>
            {t(
              'This request is awaiting settlement. Pending credits do not reduce net cost.'
            )}
          </p>
        </section>
      )}
      <section className='qr-block'>
        <h3>{t('Refund eligibility')}</h3>
        {item.event && (pending || credited) && (
          <p>
            {t(
              'This request was dispatched during confirmed degradation in a covered group.'
            )}
          </p>
        )}
        {item.reason && (
          <p>
            {t('Reason')} · {label(item.reason)}
          </p>
        )}
        {item.group_key && (
          <div className='qr-pair'>
            <span>{t('Group')}</span>
            <bdi>{item.group_key}</bdi>
          </div>
        )}
        <div className='qr-pair'>
          <span>{t('Dispatched at')}</span>
          <b>{beijing(item.sent_at_ms)}</b>
        </div>
        {event && (
          <>
            <div className='qr-pair'>
              <span>{t('Degradation period')}</span>
              <b>
                {period(
                  event,
                  item.sent_at_ms,
                  t('Under review'),
                  t('Monitoring continues')
                )}
              </b>
            </div>
            {(event.start_probe_id || event.end_probe_id) && (
              <button
                type='button'
                className='qr-link'
                ref={trigger}
                onClick={() => {
                  const container =
                    trigger.current?.closest<HTMLElement>('.qr-body') ??
                    trigger.current?.closest('.qr-center')?.parentElement
                  if (container) {
                    position.current = { container, top: container.scrollTop }
                  }
                  setShowChecks(true)
                }}
              >
                {t('Review the original checks')}
                <ChevronRight size={15} aria-hidden />
              </button>
            )}
          </>
        )}
      </section>
      <section className='qr-block'>
        {item.request_id && <RequestCopy value={item.request_id} />}
        <div className='qr-pair'>
          <span>{t('Billing source')}</span>
          <b>{label(item.source)}</b>
        </div>
        <div className='qr-pair'>
          <span>{t('Charge ID')}</span>
          <bdi>{item.charge_id}</bdi>
        </div>
        {item.event_id && (
          <div className='qr-pair'>
            <span>{t('Degradation events')}</span>
            <bdi>{item.event_id}</bdi>
          </div>
        )}
        {(item.key_review_reason || item.key_restored_quota != null) && (
          <div className='qr-pair'>
            <span>{t('API key limit restored')}</span>
            <b>
              {item.key_review_reason ? (
                t('Under review')
              ) : (
                <Quota value={item.key_restored_quota} />
              )}
            </b>
          </div>
        )}
        <small>
          {t(
            'Pending refunds do not reduce net cost. Restored key limits are not an additional credit.'
          )}
        </small>
      </section>
      <div className='mt-4 flex flex-wrap gap-2'>
        {item.statement_id && (
          <StatementButton id={item.statement_id} onStatement={onStatement} />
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
            {compose && (
              <Suspense fallback={<p role='status'>{t('Loading…')}</p>}>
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
              </Suspense>
            )}
          </>
        )}
      </div>
    </article>
  )
}

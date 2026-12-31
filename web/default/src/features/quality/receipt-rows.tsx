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
import { useQueryClient } from '@tanstack/react-query'
import axios from 'axios'
import { ArrowUpRight, ChevronRight, ReceiptText } from 'lucide-react'
import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { useQualityIdentity, useReceipt } from './api'
import { amount, beijing, receiptDate } from './format'
import { useLabels } from './hooks'
import { useReceiptPreferences } from './receipt-preferences'
import { ReceiptQueryError } from './receipt-query-state'
import { Quota } from './receipt-quota'
import { ChargeSheet } from './receipt-sheet'
import type {
  Amount,
  Charge,
  CreditItem,
  OverviewReceipt,
  OverviewPending,
  Page,
  ReceiptNotice,
} from './schema'

type Source =
  | { mode: 'notification'; notice: ReceiptNotice; summary?: OverviewReceipt }
  | { mode: 'pending'; pending: OverviewPending }
type RowsProps = Source & {
  asOf?: number
  paused?: boolean
  page?: number
  onPage?: (page: number) => void
  onCharge?: (id: string) => void
  onConflict?: () => void
}

function pendingValue(item: Charge | CreditItem) {
  return 'pending_quota' in item ? item.pending_quota : null
}

function total(
  items: (Charge | CreditItem)[],
  field: 'pending_quota' | 'refunded_quota' | 'net_quota'
) {
  let sum = 0n
  for (const item of items) {
    const value = field === 'pending_quota' ? pendingValue(item) : item[field]
    if (value == null || !/^\d+$/.test(String(value))) return null
    sum += BigInt(value)
  }
  return sum.toString()
}

export function ReceiptRows(props: RowsProps) {
  const key =
    props.mode === 'notification'
      ? [props.notice.id, props.notice.revision].join('/')
      : props.pending.statement_id
  const identity = useQualityIdentity()
  return <ReceiptList key={`${identity}/${key}`} {...props} />
}

function ReceiptList(props: RowsProps) {
  const { t, i18n } = useTranslation()
  const { reduceMotion } = useReceiptPreferences()
  const client = useQueryClient()
  const identity = useQualityIdentity()
  const [localPage, setPage] = useState(1)
  const page = props.page ?? localPage
  const [selected, setSelected] = useState<string>()
  const [showHint, setShowHint] = useState(false)
  const heading = useRef<HTMLHeadingElement>(null)
  const hint = useId()
  const pending = props.mode === 'pending' ? props.pending : undefined
  const summary = props.mode === 'notification' ? props.summary : undefined
  const query = useReceipt<Page<CreditItem | Charge>>(
    props.mode === 'notification' ? 'credits' : 'charges',
    props.mode === 'notification'
      ? {
          delivery_day: props.notice.delivery_day,
          notification_id: props.notice.id,
          expected_revision: props.notice.revision,
          p: page,
          page_size: 20,
        }
      : {
          statement_id: props.pending.statement_id,
          state: 'pending',
          p: page,
          page_size: 20,
        }
  )
  const { data, error } = query
  const items = data?.items ?? []
  const complete = data && page === 1 && data.total === items.length
  const paid = total(items, pending ? 'pending_quota' : 'refunded_quota')
  const changed =
    !!data &&
    (pending
      ? data.total !== pending.pending_count ||
        items.some(
          (row) =>
            !('state' in row) ||
            row.state !== 'pending' ||
            row.statement_id !== pending.statement_id
        ) ||
        (complete && paid !== pending.pending_quota)
      : summary &&
        (data.total !== summary.credited_count ||
          (complete && paid !== summary.credited_quota)))
  const conflict = axios.isAxiosError(error) && error.response?.status === 409
  const refresh = useCallback(() => {
    for (const path of ['notifications', 'overview', 'statements']) {
      void client.invalidateQueries({
        queryKey: ['kkai', 'quality', identity, path],
      })
    }
  }, [identity, client])
  useEffect(() => {
    if (conflict || changed) refresh()
  }, [conflict, changed, refresh])
  if (query.isPaused || query.isError) {
    return (
      <ReceiptQueryError
        error={error}
        retry={() => {
          if (conflict) {
            refresh()
            props.onConflict?.()
          } else void query.refetch()
        }}
      />
    )
  }
  if (!data) return <p role='status'>{t('Loading…')}</p>
  if (changed) {
    return (
      <p role='status'>
        {t('Refund details have changed.')}{' '}
        <Button
          variant='outline'
          size='sm'
          onClick={() => {
            refresh()
            void query.refetch()
          }}
        >
          {t('Refresh')}
        </Button>
      </p>
    )
  }
  const day = pending?.day ?? summary?.day
  const date = day ? receiptDate(day, i18n?.language) : undefined
  let title = t('Refund details')
  if (date) title = t('Refund details for {{date}}', { date })
  else if (props.mode === 'notification') {
    title = t('Credited on {{day}}', { day: props.notice.delivery_day })
  }
  const time = summary?.last_credited_at_ms
  let net = summary?.full_refund ? '0' : null
  if (complete) net = total(items, 'net_quota')
  let settledAt = t('Beijing time')
  if (time) {
    settledAt = `${beijing(time).slice(5).replace('-', '/')} ${t('Credited')}`
  } else if (
    pending &&
    !props.paused &&
    props.asOf &&
    pending.due_at_ms > props.asOf
  ) {
    settledAt = t('Settlement starts {{time}}', {
      time: beijing(pending.due_at_ms).slice(5, 16).replace('-', '/'),
    })
  }
  const value =
    pending?.pending_quota ??
    summary?.credited_quota ??
    (complete ? paid : null)
  function changePage(next: number) {
    if (props.onPage) props.onPage(next)
    else setPage(next)
    heading.current?.focus()
  }
  const creditLabel = pending ? t('Estimated refund') : t('Refund credited')
  return (
    <section className='qr-rows' data-reduced={reduceMotion}>
      <div className='qr-row-head'>
        <h2 ref={heading} tabIndex={-1}>
          <ReceiptText size={18} aria-hidden />
          {title}
        </h2>
        {items.length > 0 && (
          <button
            type='button'
            className='qr-link'
            aria-expanded={showHint}
            aria-controls={hint}
            onClick={() => setShowHint(!showHint)}
          >
            {t('Degradation period')}
            <ArrowUpRight size={14} aria-hidden />
          </button>
        )}
      </div>
      <p
        hidden={!showHint}
        id={hint}
        className='text-muted-foreground px-5 pb-3 text-sm'
      >
        {t('Select a request to check the degradation period.')}
      </p>
      {items.length === 0 ? (
        <p role='status' className='p-4 text-center'>
          {t('No records')}
        </p>
      ) : (
        <>
          <div className='qr-grid qr-thead' aria-hidden>
            <span>{t('Model / dispatch')}</span>
            <span>{t('Billing source')}</span>
            <span>{t('Charged')}</span>
            <span>{creditLabel}</span>
            <span>{t('Net cost')}</span>
          </div>
          <div>
            {items.map((item) => (
              <ReceiptRow
                key={item.charge_id}
                item={item}
                onOpen={props.onCharge ?? setSelected}
              />
            ))}
          </div>
          <footer className='qr-footer'>
            <span>{settledAt}</span>
            {value != null && (
              <span>
                {creditLabel}{' '}
                <span className={pending ? 'qr-pending' : 'qr-paid'}>
                  <Quota value={value} positive={!pending} />
                </span>
              </span>
            )}
            {net !== null && (
              <span>
                {t('Net cost')} <Quota value={net} />
              </span>
            )}
          </footer>
        </>
      )}
      {(page > 1 || data.total > data.page_size) && (
        <nav
          aria-label={t('Pagination')}
          className='flex items-center justify-between gap-3 p-3'
        >
          <Button
            variant='outline'
            disabled={page <= 1}
            size='sm'
            onClick={() => changePage(page - 1)}
          >
            {t('Previous')}
          </Button>
          {t('Page {{page}} of {{total}}', {
            page,
            total: Math.ceil(data.total / data.page_size),
          })}
          <Button
            variant='outline'
            size='sm'
            disabled={page * data.page_size >= data.total || page >= 1000000}
            onClick={() => changePage(page + 1)}
          >
            {t('Next')}
          </Button>
        </nav>
      )}
      {!props.onCharge && (
        <ChargeSheet
          chargeId={selected}
          onClose={() => setSelected(undefined)}
        />
      )}
    </section>
  )
}

function ReceiptRow({
  item,
  onOpen,
}: {
  item: CreditItem | Charge
  onOpen: (id: string) => void
}) {
  const { t } = useTranslation()
  const label = useLabels()
  const pending = 'state' in item && item.state === 'pending'
  const refund = pending ? item.pending_quota : item.refunded_quota
  const wide = [item.charged_quota, refund, item.net_quota].some(
    (v: Amount) => amount(v, '').length > 7
  )
  return (
    <button
      type='button'
      className='qr-row qr-grid'
      data-wide={wide}
      onClick={() => onOpen(item.charge_id)}
    >
      <span className='qr-model'>
        <OpenAI size={22} aria-hidden />
        <span>
          <b>{item.model}</b>
          <small>{beijing(item.sent_at_ms).slice(5).replace('-', '/')}</small>
        </span>
      </span>
      <span className='qr-source'>{label(item.source)}</span>
      <span className='qr-cost'>
        <span className='qr-label sr-only'>{t('Charged')}</span>
        <Quota value={item.charged_quota} />
      </span>
      <span className={pending ? 'qr-pending' : 'qr-paid'}>
        <Quota value={refund} positive={!pending} />
        <small>{pending ? t('Pending daily settlement') : t('Credited')}</small>
      </span>
      <span>
        <span className='qr-label sr-only'>{t('Net cost')}</span>
        <Quota value={item.net_quota} />
      </span>
      <ChevronRight size={15} aria-hidden />
    </button>
  )
}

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
import { useLocation } from '@tanstack/react-router'
import {
  ArrowDownLeft,
  ArrowRight,
  ChevronRight,
  RefreshCw,
  SlidersHorizontal,
} from 'lucide-react'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

import { useQualityIdentity, useReceipt } from './api'
import { amount, beijing } from './format'
import { useLabels } from './hooks'
import { ReceiptLink } from './receipt-link'
import { useAmountsHidden } from './receipt-preferences'
import { ReceiptQueryError } from './receipt-query-state'
import type { CreditItem, CreditPage, Destination } from './schema'

import './credit-ledger.css'

declare module '@tanstack/react-router' {
  interface HistoryState {
    qualityCreditId?: string
  }
}

const ChargeSheet = lazy(() =>
  import('./receipt-sheet').then((module) => ({ default: module.ChargeSheet }))
)

export type LedgerFilter = {
  destination: Destination
  day?: string
  page?: number
}
type LedgerProps = LedgerFilter & {
  onChange: (selection: LedgerFilter) => void
}

export function CreditLedger(props: LedgerProps) {
  const identity = useQualityIdentity()
  return <Ledger key={identity} {...props} />
}

function Ledger({ destination, day, page = 1, onChange }: LedgerProps) {
  const { t } = useTranslation()
  const labels = useLabels()
  const target = useLocation({
    select: (location) => location.state.qualityCreditId,
  })
  // Load the sheet on first use and keep it mounted for exit motion and focus restoration.
  const [chargeId, setChargeId] = useState<string | null>()
  const heading = useRef<HTMLHeadingElement>(null)
  const query = useReceipt<CreditPage>('credits', {
    destination,
    delivery_day: day,
    p: page,
    page_size: 20,
  })
  const result = query.data
  const previous = useRef<{
    destination: Destination
    day?: string
    data: CreditPage
  }>(undefined)
  useEffect(() => {
    heading.current?.focus({ preventScroll: true })
  }, [page])
  useEffect(() => {
    heading.current?.scrollIntoView?.({ block: 'nearest' })
  }, [day, destination, page, target])
  // A new deposit can shift page boundaries even when the displayed page is full.
  useEffect(() => {
    if (!result) return
    const last = previous.current
    previous.current = { destination, day, data: result }
    if (page === 1 || last?.destination !== destination || last.day !== day) {
      return
    }
    if (
      last.data.total !== result.total ||
      (last.data.page === page && last.data !== result)
    ) {
      onChange({ destination, day })
    }
  }, [day, destination, page, result, onChange])

  const totalPages = result ? Math.ceil(result.total / result.page_size) : 0
  const failed = query.isError || query.isPaused
  return (
    <section
      className='quality-ledger'
      id='quality-credit-ledger'
      aria-labelledby='credit-ledger-heading'
    >
      <div className='ledger-top'>
        <h2 id='credit-ledger-heading' tabIndex={-1} ref={heading}>
          {destination === 'wallet'
            ? t('Wallet refund credits')
            : t('Membership refund credits')}
        </h2>
        <ReceiptLink />
      </div>
      <div className='ledger-filters'>
        <span className='ledger-note'>
          <SlidersHorizontal aria-hidden='true' size={14} />
          {t('Only posted GPT refunds are shown.')} · {t('Beijing time')}
        </span>
        {destination !== 'wallet' && (
          <div
            role='group'
            aria-label={t('Refund destination')}
            className='ledger-switch'
          >
            {(['membership', 'subscription'] as const).map((value) => (
              <Button
                key={value}
                type='button'
                variant={destination === value ? 'secondary' : 'ghost'}
                size='sm'
                aria-pressed={destination === value}
                onClick={() => onChange({ destination: value, day })}
              >
                {labels(value)}
              </Button>
            ))}
          </div>
        )}
        <label className='ledger-date'>
          {t('Credit date')}
          <Input
            type='date'
            value={day ?? ''}
            max='9999-12-31'
            onChange={(event) =>
              onChange({ destination, day: event.target.value || undefined })
            }
          />
        </label>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          disabled={!day}
          onClick={() => onChange({ destination })}
        >
          {t('Last 30 days')}
        </Button>
        <Button
          type='button'
          variant='ghost'
          size='icon'
          aria-label={t('Refresh')}
          disabled={query.isFetching || query.isError || query.isPaused}
          onClick={() => void query.refetch()}
        >
          <RefreshCw aria-hidden='true' />
        </Button>
      </div>
      {failed && (
        <div className='p-5'>
          <ReceiptQueryError
            error={query.error}
            retry={() => void query.refetch()}
          />
        </div>
      )}
      {!failed && !result && (
        <p className='ledger-status' role='status'>
          {t('Loading…')}
        </p>
      )}
      {!failed && result && (
        <>
          {!result.items.length && (
            <p className='ledger-status' role='status'>
              {t('No records')}
            </p>
          )}
          {result.items.map((item) => (
            <LedgerRow
              key={item.charge_id}
              item={item}
              destination={destination}
              target={target}
              onOpen={setChargeId}
            />
          ))}
          {(page > 1 || totalPages > 1) && (
            <nav aria-label={t('Pagination')} className='ledger-pagination'>
              <Button
                size='sm'
                variant='outline'
                type='button'
                disabled={page <= 1}
                onClick={() => onChange({ destination, day, page: page - 1 })}
              >
                {t('Previous page')}
              </Button>
              <span>
                {page > totalPages
                  ? t('Page {{page}}', { page })
                  : t('Page {{page}} of {{total}}', {
                      page,
                      total: totalPages,
                    })}
              </span>
              <Button
                size='sm'
                variant='outline'
                type='button'
                disabled={page >= totalPages || page >= 1000000}
                onClick={() => onChange({ destination, day, page: page + 1 })}
              >
                {t('Next page')}
              </Button>
            </nav>
          )}
        </>
      )}
      <Suspense
        fallback={
          <p role='status' className='ledger-status'>
            {t('Loading…')}
          </p>
        }
      >
        {chargeId !== undefined && (
          <ChargeSheet
            chargeId={chargeId ?? undefined}
            onClose={() => setChargeId(null)}
          />
        )}
      </Suspense>
    </section>
  )
}

function LedgerRow(props: {
  item: CreditItem
  destination: Destination
  target?: string
  onOpen: (chargeId: string) => void
}) {
  const { t } = useTranslation()
  const labels = useLabels()
  const amountsHidden = useAmountsHidden()
  const item = props.item
  const restored =
    props.destination === 'wallet' ? t('Balance returned') : t('Quota restored')
  const matched = item.credits.some(
    (credit) => credit.credit_id === props.target
  )
  // The request's refunded_quota also includes allocations to other destinations.
  const posted = item.credits.reduce(
    (sum, credit) => sum + BigInt(credit.quota),
    0n
  )
  const latest = item.credits.at(-1)
  if (!latest) return null
  return (
    <button
      className='ledger-entry'
      type='button'
      aria-current={matched || undefined}
      onClick={() => props.onOpen(item.charge_id)}
    >
      <span className='ledger-icon'>
        <ArrowDownLeft size={17} aria-hidden='true' />
      </span>
      <span className='ledger-info'>
        <strong>{t('Automatic GPT refund')}</strong>
        <small>{beijing(latest.credited_at_ms)}</small>
      </span>
      <span className='ledger-info ledger-origin'>
        <span className='ledger-direction'>
          {labels(item.source)}
          <ArrowRight size={14} aria-hidden='true' />
          {item.source === props.destination
            ? restored
            : labels(props.destination)}
        </span>
        <small>
          <bdi>{item.model}</bdi> · {t('Used on {{day}}', { day: item.day })}
        </small>
      </span>
      <strong
        className='ledger-amount'
        aria-label={amountsHidden ? t('Amount hidden') : undefined}
      >
        {amountsHidden
          ? '••••'
          : `+${amount(posted.toString(), t('Under review'))}`}
      </strong>
      <ChevronRight className='ledger-arrow' aria-hidden='true' size={16} />
    </button>
  )
}

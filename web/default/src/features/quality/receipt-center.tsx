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
import { getRouteApi } from '@tanstack/react-router'
import { ChevronLeft, ChevronDown, ShieldCheck } from 'lucide-react'
import { type ReactNode, useState, useEffect } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'

import { useQualityIdentity, useReadNotice, useReceipt } from './api'
import { beijing } from './format'
import { useLabels, useMainAccount } from './hooks'
import { ChargeDetail, StatementSummary, ReceiptState } from './receipt-detail'
import { ReceiptQueryError } from './receipt-query-state'
import { Quota } from './receipt-quota'
import { ReceiptRows } from './receipt-rows'
import {
  noticeSearch,
  selectedNotice,
  type Charge,
  type Notice,
  type Page,
  type ReceiptSearch,
  type Statement,
} from './schema'

const route = getRouteApi('/_authenticated/usage-logs/$section')
const limit = 10
type PanelProps = {
  search: ReceiptSearch
  update: (patch: ReceiptSearch) => void
}
const cleared: ReceiptSearch = {
  charge_id: undefined,
  statement_id: undefined,
  quality: undefined,
  quality_delivery_day: undefined,
  quality_notification_id: undefined,
  quality_revision: undefined,
  quality_page: undefined,
  quality_item_page: undefined,
  quality_state: undefined,
  quality_day: undefined,
}

function QueryResult<T>({
  query,
  children,
}: {
  query: ReturnType<typeof useReceipt<T>>
  children: (value: T) => ReactNode
}) {
  const { t } = useTranslation()
  if (query.isError || query.isPaused) {
    return (
      <ReceiptQueryError
        error={query.error}
        retry={() => void query.refetch()}
      />
    )
  }
  if (!query.data) return <p role='status'>{t('Loading…')}</p>
  return children(query.data)
}

function Results<T>({
  result,
  onPage,
  children,
}: {
  result: Page<T>
  onPage: (page: number) => void
  children: ReactNode
}) {
  const { t } = useTranslation()
  const { page, total, page_size } = result
  return (
    <>
      {!result.items?.length ? (
        <p className='text-muted-foreground py-6 text-center'>
          {t('No records')}
        </p>
      ) : (
        <div className='divide-y'>{children}</div>
      )}
      {(page > 1 || total > page_size) && (
        <nav
          className='flex flex-wrap items-center justify-between gap-2'
          aria-label={t('Pagination')}
        >
          <Button
            size='sm'
            variant='outline'
            disabled={page <= 1}
            onClick={() => onPage(page - 1)}
          >
            {t('Previous')}
          </Button>
          <span>
            {t('Page {{page}} of {{total}}', {
              page,
              total: Math.ceil(total / page_size),
            })}
          </span>
          <Button
            size='sm'
            variant='outline'
            disabled={page * page_size >= total || page >= 1000000}
            onClick={() => onPage(page + 1)}
          >
            {t('Next')}
          </Button>
        </nav>
      )}
    </>
  )
}

function StatementList({ search, update }: PanelProps) {
  const { t } = useTranslation()
  const day = search.quality_day
  const query = useReceipt<Page<Statement>>('statements', {
    p: search.quality_page ?? 1,
    page_size: limit,
    from_day: day,
    to_day: day,
  })
  return (
    <QueryResult query={query}>
      {(result) => (
        <>
          {search.statement_id &&
            !result.items?.some(
              (item) => item.statement_id === search.statement_id
            ) && <StatementPanel search={search} update={update} />}
          {(!search.statement_id || !!result.items?.length) && (
            <Results
              result={result}
              onPage={(page) =>
                update({
                  quality_page: page,
                  statement_id: undefined,
                  quality_item_page: undefined,
                })
              }
            >
              {result.items?.map((item) => (
                <div key={item.statement_id}>
                  <button
                    aria-expanded={item.statement_id === search.statement_id}
                    type='button'
                    className='hover:bg-muted/50 flex w-full flex-wrap items-center justify-between gap-2 py-3 text-start'
                    onClick={() =>
                      update({
                        statement_id:
                          item.statement_id === search.statement_id
                            ? undefined
                            : item.statement_id,
                        quality_item_page: undefined,
                      })
                    }
                  >
                    <span>
                      <ChevronDown
                        aria-hidden
                        className={
                          item.statement_id === search.statement_id
                            ? 'mr-2 inline size-4 rotate-180'
                            : 'mr-2 inline size-4'
                        }
                      />
                      {item.day} <ReceiptState state={item.state} />
                    </span>
                    <span className='text-muted-foreground grid text-end text-xs'>
                      <span>
                        {t('Credited')} · <Quota value={item.refunded_quota} />
                      </span>
                      <span>
                        {t('Pending daily settlement')} ·{' '}
                        <Quota value={item.pending_quota} />
                      </span>
                    </span>
                  </button>
                  {item.statement_id === search.statement_id && (
                    <div className='space-y-3 pb-4'>
                      <StatementPanel search={search} update={update} />
                    </div>
                  )}
                </div>
              ))}
            </Results>
          )}
        </>
      )}
    </QueryResult>
  )
}

function ChargeList({ search, update }: PanelProps) {
  const { t } = useTranslation()
  const label = useLabels()
  const [today] = useState(() => beijing(Date.now()).slice(0, 10))
  const id = search.statement_id
  const query = useReceipt<Page<Charge>>('charges', {
    p: (id ? search.quality_item_page : search.quality_page) ?? 1,
    page_size: limit,
    statement_id: id,
    day: id ? undefined : search.quality_day || today,
    state: id ? undefined : search.quality_state,
  })
  return (
    <QueryResult query={query}>
      {(result) => (
        <Results
          result={result}
          onPage={(page) =>
            update(id ? { quality_item_page: page } : { quality_page: page })
          }
        >
          {result.items?.map((item) => (
            <button
              type='button'
              className='hover:bg-muted/50 flex w-full flex-wrap items-center justify-between gap-2 py-3 text-start'
              key={item.charge_id}
              onClick={() => update({ charge_id: item.charge_id })}
            >
              <span className='grid gap-1 text-sm'>
                <span className='font-semibold'>
                  {item.model} · {label(item.source)}
                </span>
                <span className='text-muted-foreground text-xs tabular-nums'>
                  {beijing(item.sent_at_ms).slice(-8)} · {item.request_id}
                </span>
              </span>
              <span className='grid grow grid-cols-3 gap-x-2 text-end text-xs sm:grow-0 sm:gap-x-6'>
                <span className='grid gap-1'>
                  {t('Charged')}{' '}
                  <Quota
                    value={
                      item.state === 'awaiting_charge'
                        ? null
                        : item.charged_quota
                    }
                  />
                </span>
                {item.state === 'credited' ? (
                  <span className='grid gap-1 text-emerald-700 dark:text-emerald-300'>
                    {t('Credited')}{' '}
                    <Quota value={item.refunded_quota} positive />
                  </span>
                ) : (
                  <span className='self-center'>
                    <ReceiptState state={item.state} />
                  </span>
                )}
                <span className='grid gap-1'>
                  {t('Net cost')}{' '}
                  <Quota
                    value={
                      item.state === 'awaiting_charge' ? null : item.net_quota
                    }
                  />
                </span>
              </span>
            </button>
          ))}
        </Results>
      )}
    </QueryResult>
  )
}

function Notices({ search, update }: PanelProps) {
  const { t } = useTranslation()
  const query = useReceipt<Page<Notice>>('notifications', {
    p: search.quality_page ?? 1,
    page_size: limit,
  })
  const read = useReadNotice()
  return (
    <QueryResult query={query}>
      {(result) => (
        <>
          <p role='status'>
            {t('Unread')} · {result.unread_count ?? 0}
          </p>
          {read.isError && (
            <ReceiptQueryError
              error={read.error}
              retry={() => {
                read.reset()
                void query.refetch()
              }}
            />
          )}
          <Results
            result={result}
            onPage={(page) => update({ quality_page: page })}
          >
            {result.items?.map((item) => (
              <article key={item.id} className='space-y-2 py-3'>
                <h3 className='font-medium'>
                  {item.delivery_day} · {t('New credits')}{' '}
                  <Quota value={item.credited_quota} />
                </h3>
                <p className='text-xs'>
                  {t('Under review')} × {item.review_count}
                </p>
                <div className='flex flex-wrap gap-2'>
                  <Button
                    size='sm'
                    variant='outline'
                    onClick={() =>
                      update({
                        ...noticeSearch(item),
                        quality_item_page: undefined,
                      })
                    }
                  >
                    {t('View receipt')}
                  </Button>
                  {item.statement_ids?.map((id) => (
                    <Button
                      size='sm'
                      key={id}
                      variant='outline'
                      onClick={() => update({ statement_id: id })}
                    >
                      {t('Daily statement')} · {id}
                    </Button>
                  ))}
                  {item.read_revision !== item.revision && (
                    <Button
                      size='sm'
                      variant='secondary'
                      onClick={() =>
                        read.mutate({ id: item.id, revision: item.revision })
                      }
                      disabled={read.isPending || read.isError}
                    >
                      {t('Mark as read')}
                    </Button>
                  )}
                </div>
              </article>
            ))}
          </Results>
        </>
      )}
    </QueryResult>
  )
}

function StatementPanel(props: PanelProps) {
  const query = useReceipt<Statement>(
    `statements/${encodeURIComponent(props.search.statement_id ?? '')}`
  )
  return (
    <QueryResult query={query}>
      {(item) => (
        <>
          <StatementSummary item={item} />
          <ChargeList {...props} />
        </>
      )}
    </QueryResult>
  )
}

function ChargePanel({ search, update }: PanelProps) {
  const query = useReceipt<Charge>(
    `charges/${encodeURIComponent(search.charge_id ?? '')}`
  )
  return (
    <QueryResult query={query}>
      {(item) => (
        <ChargeDetail
          key={item.charge_id}
          item={item}
          onStatement={(id) =>
            update({ charge_id: undefined, statement_id: id })
          }
        />
      )}
    </QueryResult>
  )
}

function ReceiptPanel(props: PanelProps) {
  const { t } = useTranslation()
  const label = useLabels()
  const [today] = useState(() => beijing(Date.now()).slice(0, 10))
  const { search, update } = props
  if (
    search.charge_id ||
    (search.statement_id && search.quality !== 'statements')
  ) {
    return (
      <>
        <Button
          variant='ghost'
          size='sm'
          onClick={() =>
            update(
              search.charge_id
                ? { charge_id: undefined, quality: search.quality ?? 'charges' }
                : {
                    statement_id: undefined,
                    quality_item_page: undefined,
                    quality: search.quality ?? 'statements',
                  }
            )
          }
        >
          <ChevronLeft aria-hidden='true' />
          {t('Back')}
        </Button>
        {search.charge_id ? (
          <ChargePanel {...props} />
        ) : (
          <StatementPanel {...props} />
        )}
      </>
    )
  }
  const notice = selectedNotice(search)
  if (notice) {
    const back = () =>
      update({
        ...cleared,
        quality: 'notifications',
        quality_page: search.quality_page,
      })
    return (
      <>
        <Button variant='ghost' size='sm' onClick={back}>
          <ChevronLeft aria-hidden />
          {t('Notifications')}
        </Button>
        <ReceiptRows
          mode='notification'
          notice={notice}
          page={search.quality_item_page}
          onPage={(quality_item_page) => update({ quality_item_page })}
          onCharge={(charge_id) => update({ charge_id })}
          onConflict={back}
        />
      </>
    )
  }
  const section = search.quality
  const tabs = [
    ['statements', t('Daily statements')],
    ['charges', t('Requests')],
    ['notifications', t('Notifications')],
  ] as const
  return (
    <>
      <div className='flex flex-wrap gap-2'>
        {tabs.map(([key, text]) => (
          <Button
            key={key}
            size='sm'
            variant={section === key ? 'default' : 'outline'}
            aria-pressed={section === key}
            onClick={() => update({ ...cleared, quality: key })}
          >
            {text}
          </Button>
        ))}
      </div>
      {section !== 'notifications' && (
        <div className='flex flex-wrap items-center gap-2'>
          <label className='grid gap-1 text-xs'>
            {t('Consumption day')}
            <Input
              type='date'
              value={search.quality_day ?? (section === 'charges' ? today : '')}
              onChange={(e) =>
                update({
                  quality_page: undefined,
                  quality_day: e.target.value || undefined,
                  statement_id: undefined,
                  quality_item_page: undefined,
                })
              }
            />
          </label>
          {section === 'charges' && (
            <label className='grid gap-1 text-xs'>
              {t('Status')}
              <NativeSelect
                value={search.quality_state ?? ''}
                onChange={(e) =>
                  update({
                    quality_page: undefined,
                    quality_state: (e.target.value ||
                      undefined) as ReceiptSearch['quality_state'],
                  })
                }
              >
                <option value=''>{t('All statuses')}</option>
                {[
                  'pending',
                  'credited',
                  'review',
                  'excluded',
                  'awaiting_charge',
                ].map((state) => (
                  <option key={state} value={state}>
                    {label(state)}
                  </option>
                ))}
              </NativeSelect>
            </label>
          )}
          {section === 'statements' && (
            <Button
              variant='ghost'
              size='sm'
              onClick={() =>
                update({
                  quality_day: undefined,
                  quality_page: undefined,
                  statement_id: undefined,
                  quality_item_page: undefined,
                })
              }
            >
              {t('Last 30 days')}
            </Button>
          )}
        </div>
      )}
      {section === 'charges' && <ChargeList {...props} />}
      {section === 'notifications' && <Notices {...props} />}
      {section === 'statements' && <StatementList {...props} />}
    </>
  )
}

export function ReceiptCenter({ showTrigger }: { showTrigger: boolean }) {
  const { t } = useTranslation()
  const identity = useQualityIdentity()
  const platform = useMainAccount()
  const search = route.useSearch()
  const navigate = route.useNavigate()
  const partial =
    !!(
      search.quality_delivery_day ||
      search.quality_notification_id ||
      search.quality_revision
    ) && !selectedNotice(search)
  useEffect(() => {
    if (!platform || !partial) return
    void navigate({
      replace: true,
      resetScroll: false,
      search: (prev) => ({
        ...prev,
        quality_delivery_day: undefined,
        quality_notification_id: undefined,
        quality_revision: undefined,
        quality_item_page: undefined,
      }),
    })
  }, [navigate, partial, platform])
  if (!platform) return null
  function update(patch: ReceiptSearch) {
    void navigate({
      search: (previous) => ({ ...previous, ...patch }),
      replace: patch === cleared,
      resetScroll: false,
    })
  }
  const open = Boolean(
    search.statement_id || search.charge_id || search.quality
  )
  return (
    <>
      {showTrigger && (
        <Button
          variant='outline'
          size='sm'
          onClick={() => update({ ...cleared, quality: 'statements' })}
        >
          <ShieldCheck aria-hidden='true' />
          {t('GPT protection')}
        </Button>
      )}
      <Dialog
        open={open}
        onOpenChange={(value) => {
          if (!value) update(cleared)
        }}
        title={t('My GPT refunds')}
        description={t('Beijing time')}
        contentClassName='max-h-[92dvh] max-sm:w-[96vw] sm:max-w-3xl'
        bodyClassName='qr-center space-y-4 text-sm wrap-anywhere'
      >
        {open && (
          <ReceiptPanel key={identity} search={search} update={update} />
        )}
      </Dialog>
    </>
  )
}

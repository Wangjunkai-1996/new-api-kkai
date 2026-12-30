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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useQualityIdentity } from '@/features/quality/api'
import { amount, beijing } from '@/features/quality/format'
import type { Page } from '@/features/quality/schema'

import {
  useAdminQuality,
  useQualityGroups,
  type AdminGroup,
  type Batch,
  type Incident,
  type QualityAction,
  type Review,
  type Schedule,
  type Simulation,
} from './quality-admin'
import { QualityConfirm } from './quality-confirm'

type Tab = 'simulations' | 'events' | 'batches' | 'reviews'
type RecordRow = Simulation | Incident | Batch | Review
type Command = (target: QualityAction) => void

export function QualitySettlement() {
  const identity = useQualityIdentity()
  return <QualityConsole key={identity} />
}

function QualityConsole() {
  const { t } = useTranslation()
  const cfg = useAdminQuality<Schedule>('settings')
  const groups = useQualityGroups(cfg.isSuccess)
  const [target, setTarget] = useState<QualityAction>()
  const [tab, setTab] = useState<Tab>('simulations')
  const [group, setGroup] = useState('')
  const [page, setPage] = useState(1)
  const rows = useAdminQuality<Page<RecordRow>>(
    tab,
    {
      group_uid: tab === 'batches' ? undefined : group || undefined,
      p: page,
      page_size: 15,
    },
    cfg.isSuccess && groups.isSuccess
  )
  const tabs: Record<Tab, string> = {
    simulations: t('Simulations'),
    events: t('Incidents'),
    batches: t('Settlement batches'),
    reviews: t('Review queue'),
  }
  if (cfg.isLoading || groups.isLoading) {
    return <p role='status'>{t('Loading...')}</p>
  }
  if (!cfg.data || cfg.isError || groups.isError) {
    return <p role='status'>{t('Unavailable')}</p>
  }
  const catalog = groups.data?.items ?? []
  const selected = catalog.find((item) => item.group_uid === group)
  const items = rows.data?.items ?? []
  const settings = cfg.data
  return (
    <section className='grid min-w-0 gap-5 text-sm'>
      <header className='flex flex-wrap items-center justify-between gap-3 rounded-xl border p-4'>
        <div>
          <h2 className='text-base font-semibold'>
            {t('Settlement time (Beijing)')} · {settings.settlement_time}
          </h2>
          <p className='text-muted-foreground mt-1'>
            {settings.paused ? t('Paused') : t('Active')} · v{settings.version}
          </p>
        </div>
        <Button
          size='sm'
          variant='outline'
          onClick={() => setTarget({ kind: 'settings', settings })}
        >
          {t('Edit')}
        </Button>
      </header>
      <div className='flex flex-wrap gap-1 border-b pb-3'>
        {(Object.keys(tabs) as Tab[]).map((key) => (
          <Button
            key={key}
            size='sm'
            aria-pressed={tab === key}
            variant={key === tab ? 'secondary' : 'ghost'}
            onClick={() => {
              setPage(1)
              setTab(key)
            }}
          >
            {tabs[key]}
          </Button>
        ))}
      </div>
      <div className='flex flex-wrap items-center gap-2'>
        {tab !== 'batches' && (
          <select
            aria-label={t('Group')}
            value={group}
            onChange={(e) => {
              setGroup(e.target.value)
              setPage(1)
            }}
            className='bg-background h-9 max-w-full rounded-md border px-2'
          >
            <option value=''>{t('All groups')}</option>
            {catalog.map((g) => (
              <option key={g.group_uid} value={g.group_uid}>
                {g.group_key}
              </option>
            ))}
          </select>
        )}
        {tab === 'simulations' && (
          <Button
            size='sm'
            disabled={!selected}
            onClick={() =>
              selected && setTarget({ kind: 'simulate', group: selected })
            }
          >
            {t('Run simulation')}
          </Button>
        )}
        {tab === 'simulations' &&
          selected?.supports_initial_window &&
          selected.mode === 'off' &&
          selected.policy_version === '1' && (
            <Button
              size='sm'
              variant='outline'
              onClick={() =>
                setTarget({
                  kind: 'simulate',
                  group: selected,
                  initialWindow: true,
                })
              }
            >
              {t('Test a settled interval')}
            </Button>
          )}
        <Button
          variant='outline'
          size='sm'
          className='ms-auto'
          disabled={rows.isFetching}
          onClick={() => {
            void groups.refetch()
            void rows.refetch()
            void cfg.refetch()
          }}
        >
          {t('Refresh')}
        </Button>
      </div>
      {tab === 'simulations' && (
        <p className='text-muted-foreground'>
          {t('Simulations do not issue refunds.')}{' '}
          {t('Verify a matching simulation before enabling coverage.')}
        </p>
      )}
      {rows.isError && <p role='alert'>{t('Unavailable')}</p>}
      {rows.isLoading && <p role='status'>{t('Loading...')}</p>}
      {rows.isSuccess && items.length === 0 && (
        <p className='text-muted-foreground py-6 text-center'>{t('No data')}</p>
      )}
      {rows.isSuccess && (
        <ul className='grid min-w-0 divide-y'>
          {items.map((row) => (
            <li
              className='flex min-w-0 flex-wrap items-center justify-between gap-3 py-4 wrap-anywhere'
              key={rowID(row)}
            >
              <QualityRow
                row={row}
                groups={catalog}
                paused={settings.paused}
                act={setTarget}
              />
            </li>
          ))}
        </ul>
      )}
      {rows.isSuccess && (page > 1 || rows.data.total > 15) && (
        <nav
          aria-label={t('Pagination')}
          className='flex items-center justify-between'
        >
          <Button
            size='sm'
            variant='outline'
            disabled={page === 1}
            onClick={() => setPage(page - 1)}
          >
            {t('Previous')}
          </Button>
          <span>
            {t('Page {{page}} of {{total}}', {
              page,
              total: Math.ceil(rows.data.total / 15),
            })}
          </span>
          <Button
            size='sm'
            variant='outline'
            disabled={page * 15 >= rows.data.total}
            onClick={() => setPage(page + 1)}
          >
            {t('Next')}
          </Button>
        </nav>
      )}
      {target && (
        <QualityConfirm
          target={target}
          close={() => {
            setTarget(undefined)
            if (target.kind === 'simulate') {
              setGroup(target.group.group_uid)
              setPage(1)
            }
          }}
        />
      )}
    </section>
  )
}

function rowID(row: RecordRow) {
  if ('id' in row) return row.id
  if ('batch_id' in row) return row.batch_id
  return row.event_id
}

function QualityRow(props: {
  row: RecordRow
  groups: AdminGroup[]
  paused: boolean
  act: Command
}) {
  const { t } = useTranslation()
  const row = props.row
  const labels: Record<string, string> = {
    queued: t('Queued'),
    completed: t('Completed'),
    verified: t('Verified'),
    blocked: t('Blocked'),
    running: t('Running'),
    partial: t('Partial'),
    open: t('Open'),
    recheck: t('Recheck'),
    confirm_eligible: t('Confirm eligible'),
    confirm_excluded: t('Confirm excluded'),
    ok: t('Normal'),
    review: t('Under review'),
    gap: t('Incomplete evidence'),
  }
  if ('batch_id' in row) {
    return (
      <>
        <div>
          <h3 className='font-medium'>
            {row.day} · {labels[row.state] ?? row.state}
          </h3>
          <p>
            {t('Delivery date')} · {row.delivery_day} · {t('Credited')}{' '}
            {row.credited_count} · {amount(row.refunded_quota, '—')}
          </p>
          {row.credited_users != null && (
            <p className='text-muted-foreground'>
              {t('Users')} {row.credited_users} · {row.day} ·{' '}
              {t('Pending daily settlement')}{' '}
              {amount(row.day_pending_quota, '—')} · {t('Under review')}{' '}
              {row.day_review_count}
            </p>
          )}
          <small className='text-muted-foreground'>{row.batch_id}</small>
        </div>
        {row.state === 'partial' && (
          <Button
            size='sm'
            variant='outline'
            onClick={() => props.act({ kind: 'retry', batch: row })}
          >
            {t('Retry batch')}
          </Button>
        )}
      </>
    )
  }
  if ('confirmed_until_ms' in row) {
    return (
      <div>
        <h3 className='font-medium'>
          {row.group_key} · v{row.policy_version} ·{' '}
          {labels[row.evidence_state] ?? row.evidence_state}
        </h3>
        <p>
          {beijing(row.start_at_ms)} →{' '}
          {row.end_at_ms ? beijing(row.end_at_ms) : t('Monitoring continues')}
        </p>
        <p>
          {t('Confirmed through')} · {beijing(row.confirmed_until_ms)}
        </p>
        <small className='text-muted-foreground'>
          {row.event_id} · {row.start_probe_id} → {row.end_probe_id || '—'}
        </small>
      </div>
    )
  }
  const group = props.groups.find((g) => g.group_uid === row.group_uid)
  const title = group?.group_key ?? row.group_uid
  if ('reason' in row) {
    return (
      <>
        <div>
          <h3 className='font-medium'>
            {title} · {labels[row.state] ?? row.state} · {row.reason}
          </h3>
          <p>
            {beijing(row.start_at_ms)} → {beijing(row.end_at_ms)}
          </p>
          <small className='text-muted-foreground'>
            {row.id} · {row.charge_id || row.event_id} {row.evidence}
          </small>
        </div>
        {row.state === 'open' &&
          (row.charge_id ||
            row.reason === 'model_unresolved' ||
            row.end_at_ms > row.start_at_ms) && (
            <Button
              size='sm'
              variant='outline'
              onClick={() => props.act({ kind: 'resolve', review: row })}
            >
              {t('Review evidence')}
            </Button>
          )}
      </>
    )
  }
  const current = group?.policy_version === row.policy_version
  const valid =
    current &&
    !group?.coverage_blocked &&
    row.review_count === 0 &&
    Number.isSafeInteger(row.verified_count) &&
    row.verified_count > 0 &&
    row.verified_count <= row.count
  return (
    <>
      <div>
        <h3 className='font-medium'>
          {title} · {row.day} · v{row.policy_version} ·{' '}
          {labels[row.state] ?? row.state}
        </h3>
        <p>
          {row.window && (
            <span className='block text-sm tabular-nums'>
              {t('Trial interval (Beijing)')} · {beijing(row.window.start_ms)} →{' '}
              {beijing(row.window.end_ms)}
            </span>
          )}
          {t('Matched')} {row.matched}/{row.count} ·{' '}
          {t('Pending daily settlement')} {amount(row.pending_quota, '—')} ·{' '}
          {t('Under review')} {row.review_count}
        </p>
        {row.wallet_quota != null && row.matched > 0 && (
          <p>
            {t('Wallet')} {amount(row.wallet_quota, '—')} · {t('Membership')}{' '}
            {amount(row.membership_quota, '—')} · {t('Subscription')}{' '}
            {amount(row.subscription_quota, '—')}
          </p>
        )}
        {row.verified_count != null && (
          <p className='text-muted-foreground'>
            {t('Verified charges')} · {row.verified_count} ·{' '}
            {t('If all verified charges fell within an incident')} ·{' '}
            {amount(row.replay_quota, '—')}
          </p>
        )}
        <small className='text-muted-foreground'>{row.id}</small>
        {group?.blocked_reason && <p>{group.blocked_reason}</p>}
      </div>
      {row.state === 'completed' && (
        <Button
          size='sm'
          variant='outline'
          disabled={!valid}
          onClick={() => props.act({ kind: 'verify', simulation: row })}
        >
          {t('Verify simulation')}
        </Button>
      )}
      {row.state === 'verified' && group?.mode === 'off' && (
        <Button
          size='sm'
          disabled={!valid || props.paused || !!group.blocked_reason}
          onClick={() => props.act({ kind: 'enable', group, simulation: row })}
        >
          {t('Enable coverage')}
        </Button>
      )}
    </>
  )
}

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
import { describe, expect, test } from 'vitest'

import type {
  GroupStatusEntry,
  GroupStatusResult,
} from '@/features/group-status/types'

import journey from '../../../../../docs/kkai/gpt-quality-guarantee/development/fixtures/receipt-journey.json'
import {
  canSettle,
  detectionWindow,
  selectOverviewCard,
} from './overview-state'
import { overviewSchema, type Statement } from './schema'

const { paid, acknowledged, pending, supplement, transfer, watch } =
  journey.cases
describe('receipt selection', () => {
  test.each(Object.entries(journey.cases))(
    '%s follows the journey',
    (_name, item) => {
      const expected = item.expected.primary
      expect(
        selectOverviewCard(
          overviewSchema.parse(item.overview.data),
          item.notifications.data
        ).kind
      ).toBe(expected === 'pending_paused' ? 'pending' : expected)
    }
  )
  test('does not combine mismatching pages or show an earlier unread delivery', () => {
    expect(
      selectOverviewCard(paid.overview.data, supplement.notifications.data).kind
    ).toBe('syncing')
    expect(
      selectOverviewCard(paid.overview.data, acknowledged.notifications.data)
        .kind
    ).toBe('syncing')
    const latest = acknowledged.notifications.data.items[0]
    const earlier = transfer.notifications.data.items[0]
    const notifications = {
      ...acknowledged.notifications.data,
      total: 2,
      items: [latest, earlier],
      unread_count: 1,
    }
    const overview = {
      ...acknowledged.overview.data,
      unread_count: 1,
      receipt: transfer.overview.data.receipt,
    }
    expect(selectOverviewCard(overview, notifications)).toEqual({
      kind: 'compact',
      previous: { notice: latest },
    })
    expect(
      selectOverviewCard(
        { ...overview, as_of_ms: overview.as_of_ms + 86400000 },
        notifications
      ).kind
    ).toBe('watch')
    expect(
      selectOverviewCard(
        { ...overview, pending: pending.overview.data.pending },
        notifications
      )
    ).toMatchObject({ kind: 'pending', previous: { notice: latest } })
    expect(
      selectOverviewCard(
        { ...paid.overview.data, pending: pending.overview.data.pending },
        paid.notifications.data
      ).kind
    ).toBe('paid')
    expect(
      selectOverviewCard(
        { ...watch.overview.data, coverage_active: false },
        watch.notifications.data
      ).kind
    ).toBe('history')
  })
  test('only the exact acknowledged revision stays collapsed', () => {
    const confirmed = {
      day: paid.ledger_day,
      receipt: paid.overview.data.receipt,
    }
    expect(
      selectOverviewCard(
        acknowledged.overview.data,
        acknowledged.notifications.data,
        confirmed
      )
    ).toMatchObject({
      kind: 'compact',
      previous: { summary: confirmed.receipt },
    })
    expect(
      selectOverviewCard(
        supplement.overview.data,
        supplement.notifications.data,
        confirmed
      ).kind
    ).toBe('paid')
  })
  test('only transforms a fully settled statement covering the earlier pending items', () => {
    const before = pending.overview.data.pending
    const after = paid.overview.data.receipt
    const statement: Statement = {
      statement_id: before.statement_id,
      state: 'credited',
      day: before.day,
      credited_count: 3,
      review_count: 0,
      pending_quota: '0',
      refunded_quota: after.credited_quota,
      revision: '3',
    }
    expect(canSettle(before, after, statement)).toBe(true)
    for (const change of [
      { pending_quota: '1' },
      { pending_quota: null },
      { refunded_quota: '1' },
      { credited_count: 2 },
      { statement_id: 'another' },
      { state: 'partial' },
      { day: '2026-11-04' },
    ]) {
      expect(canSettle(before, after, { ...statement, ...change })).toBe(false)
    }
    for (const change of [
      { statement_id: null },
      { credited_count: 2 },
      { credited_quota: '619999' },
    ]) {
      expect(canSettle(before, { ...after, ...change }, statement)).toBe(false)
    }
  })
})
const generated_at = 1798650000
const end = generated_at * 1000
const events = Array.from({ length: 12 }, (_, index) => ({
  ts: generated_at - index * 300,
  probe_id: `p${index}`,
  status: 'passed' as const,
}))
type Probe = NonNullable<
  GroupStatusEntry['candy_check']
>['recent_events'][number]
function group(recent_events: Probe[], name = 'group'): GroupStatusEntry {
  return {
    group: name,
    desc: name,
    status: 'operational',
    confidence: 'high',
    message: '',
    confidence_status: 'excellent',
    experience_label: 'normal',
    display_message: '',
    request_count: 1,
    success_rate: 1,
    avg_latency_ms: 20,
    avg_ttft_ms: 1,
    updated_at: generated_at,
    sampled_at: generated_at,
    stale: false,
    data_source: 'redis',
    recent_events: [],
    quality: {
      group_uid: name,
      policy_version: '1',
      effective_at_ms: 1,
      mode: 'covered',
    },
    candy_check: { model: 'GPT', recent_events },
  }
}
function detect(...groups: GroupStatusEntry[]) {
  const data: GroupStatusResult = {
    generated_at,
    groups,
    window: '1h',
    window_minutes: 60,
    window_hours: 1,
    data_source: 'redis',
    redis_available: true,
  }
  return detectionWindow(data)
}

describe('independent checks, not request success rates', () => {
  test('covers twelve left-open, right-closed five-minute slots and ignores duplicate probes within one group', () => {
    const checked = detect(
      group([
        ...events,
        { ...events[0], status: 'degraded' },
        { ts: generated_at, checked_at_ms: end - 3600000, status: 'degraded' },
        { ts: generated_at, checked_at_ms: end + 1, status: 'degraded' },
      ])
    )
    expect(checked?.slots).toHaveLength(12)
    expect(
      checked?.slots.every((slot) => slot.status === 'passed' && !slot.gap)
    ).toBe(true)
    expect(checked?.lastCheck).toBe(end)
    const boundary = detect(
      group([
        { ts: 0, checked_at_ms: end - 3600000 + 1, status: 'suspected' },
        { ts: generated_at - 300, status: 'degraded' },
        { ts: 0, checked_at_ms: end - 300000 + 1, status: 'wrong' },
      ])
    )
    expect(boundary?.slots[0].status).toBe('suspected')
    expect(boundary?.slots[10].status).toBe('degraded')
    expect(boundary?.slots[11].status).toBe('suspected')
    expect(boundary?.lastCheck).toBe(end - 299999)
  })
  test('aggregates closing groups independently, keeps gaps and prioritises confirmed events', () => {
    const other = group(
      [
        { ...events[0], status: 'degraded' },
        { ...events[1], status: 'failed' },
      ],
      'second'
    )
    if (other.quality) other.quality.mode = 'closing'
    const mixed = detect(
      group(events),
      other,
      group(
        [
          { ...events[0], status: 'wrong' },
          { ...events[0], probe_id: 'fail', status: 'failed' },
        ],
        'third'
      )
    )
    expect(mixed?.slots[11]).toMatchObject({ status: 'degraded', gap: true })
    expect(mixed?.slots[10]).toMatchObject({ status: 'unknown', gap: true })
    expect(mixed?.slots[0]).toMatchObject({ status: 'unknown', gap: true })
    if (other.quality) other.quality.coverage_blocked = true
    expect(
      detect(group(events), other)?.slots.every(
        (slot) => slot.status === 'passed'
      )
    ).toBe(true)
    expect(
      detect({ ...group(events), stale: true })?.slots.every(
        (slot) => slot.status === 'unknown'
      )
    ).toBe(true)
    expect(detect(group([]))).toBeUndefined()
    const missing = detect(group([...events, { ts: 0, status: 'passed' }]))
    expect(missing?.slots.every((slot) => slot.status === 'unknown')).toBe(true)
    expect(detect(group([{ ...events[0], status: 'failed' }]))).toBeUndefined()
    expect(detect(other)).toBeUndefined()
  })
})

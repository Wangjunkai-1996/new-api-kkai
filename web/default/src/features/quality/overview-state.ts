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
import type { GroupStatusResult } from '@/features/group-status/types'

import { beijing } from './format'
import {
  isCovered,
  receiptId,
  type Notice,
  type Overview,
  type OverviewPending,
  type OverviewReceipt,
  type Page,
  type Statement,
} from './schema'

export type RecentConfirmation = { receipt: OverviewReceipt; day: string }
export type ReadReceipt = { notice: Notice; summary?: OverviewReceipt }
export type OverviewCard =
  | { kind: 'paid'; receipt: OverviewReceipt }
  | { kind: 'pending'; pending: OverviewPending; previous?: ReadReceipt }
  | { kind: 'compact'; previous: ReadReceipt }
  | { kind: 'watch' }
  | { kind: 'history' }
  | { kind: 'hidden' }
  | { kind: 'syncing' }

export function selectOverviewCard(
  data: Overview,
  notifications: Page<Notice>,
  confirmed?: RecentConfirmation
): OverviewCard {
  const latest = notifications.items?.[0]
  const today = beijing(data.as_of_ms).slice(0, 10)
  const receipt = data.receipt
  const matching =
    latest &&
    receipt &&
    latest.id === receipt.id &&
    latest.revision === receipt.revision &&
    latest.delivery_day === receipt.delivery_day &&
    latest.read_revision === receipt.read_revision &&
    String(latest.credited_quota) === receipt.credited_quota

  // Two independent queries can cross a delivery or a mark-read operation.
  // Never borrow a version from one response to display the other one's amount.
  if (
    notifications.unread_count !== data.unread_count ||
    (!latest && (receipt || notifications.total > 0)) ||
    (latest && !notifications.total) ||
    (receipt && latest && receipt.delivery_day > latest.delivery_day) ||
    (latest && latest.read_revision !== latest.revision && !matching) ||
    (latest &&
      latest.read_revision === latest.revision &&
      receipt?.delivery_day === latest.delivery_day)
  ) {
    return { kind: 'syncing' }
  }

  let previous: ReadReceipt | undefined
  if (latest) {
    const accepted =
      confirmed?.day === today &&
      confirmed.receipt.id === latest.id &&
      confirmed.receipt.revision === latest.revision
    if (matching && !accepted) return { kind: 'paid', receipt }
    if (accepted || latest.delivery_day === today) {
      previous = {
        notice: latest,
        summary: accepted ? confirmed.receipt : undefined,
      }
    }
  }
  if (data.pending) return { kind: 'pending', pending: data.pending, previous }
  if (previous) return { kind: 'compact', previous }
  if (data.coverage_active) return { kind: 'watch' }
  if (latest || data.lifetime.credited_count || data.review_count) {
    return { kind: 'history' }
  }
  return { kind: 'hidden' }
}

export function canSettle(
  previous: OverviewPending,
  next: OverviewReceipt,
  statement: Statement
) {
  return (
    previous.statement_id === next.statement_id &&
    statement.statement_id === next.statement_id &&
    statement.day === previous.day &&
    next.day === previous.day &&
    String(statement.pending_quota) === '0' &&
    statement.state === 'credited' &&
    statement.credited_count >= previous.pending_count &&
    /^\d+$/.test(String(statement.refunded_quota)) &&
    BigInt(String(statement.refunded_quota)) >=
      BigInt(previous.pending_quota) &&
    next.credited_count >= previous.pending_count &&
    BigInt(next.credited_quota) >= BigInt(previous.pending_quota)
  )
}

const interval = 300_000
type Sample = 'degraded' | 'suspected' | 'passed' | 'unknown'
type Slot = { end: number; status: Sample; gap: boolean }
export type DetectionWindow = { slots: Slot[]; lastCheck: number }

export function detectionWindow(
  result: GroupStatusResult
): DetectionWindow | undefined {
  const end = result.generated_at * 1000
  if (
    !Number.isSafeInteger(end) ||
    end <= 0 ||
    end > 8640000000000000 ||
    !Array.isArray(result.groups)
  ) {
    return
  }
  const groups = result.groups.filter((group) => isCovered(group?.quality))
  if (!groups.length) return
  const slots = Array.from({ length: 12 }, (_, index): Slot => ({
    end: end - (11 - index) * interval,
    status: 'passed',
    gap: false,
  }))
  let lastCheck = 0

  for (const group of groups) {
    const seen = new Set<string>()
    const observed = new Set<number>()
    const candy = group.candy_check
    let unreliable =
      group.stale ||
      group.quality?.evidence_state === 'gap' ||
      group.quality?.evidence_state === 'review'
    const events =
      candy && !candy.unavailable && Array.isArray(candy.recent_events)
        ? candy.recent_events
        : []
    for (const event of events) {
      const ms = event?.checked_at_ms ?? event?.ts * 1000
      if (!Number.isSafeInteger(ms) || ms <= 0) {
        // A missing timestamp cannot be assigned to any individual slot.
        unreliable = true
        continue
      }
      if (ms > end || ms <= end - 12 * interval) continue
      if (event.probe_id && receiptId.safeParse(event.probe_id).success) {
        if (seen.has(event.probe_id)) continue
        seen.add(event.probe_id)
      }
      const slot = slots[11 - Math.floor((end - ms) / interval)]
      observed.add(slot.end)
      if (event.status === 'degraded') {
        slot.status = 'degraded'
      } else if (event.status === 'wrong' || event.status === 'suspected') {
        if (slot.status !== 'degraded') slot.status = 'suspected'
      } else if (event.status !== 'passed') {
        slot.gap = true
        continue
      }
      lastCheck = Math.max(lastCheck, ms)
    }
    for (const slot of slots) {
      if (unreliable || !observed.has(slot.end)) slot.gap = true
      if (slot.gap && slot.status === 'passed') slot.status = 'unknown'
    }
  }
  if (!lastCheck) return
  return { slots, lastCheck }
}

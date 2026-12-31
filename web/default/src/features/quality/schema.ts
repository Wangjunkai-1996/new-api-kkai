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
import z from 'zod'

export type GroupQuality = {
  group_uid: string
  policy_version: string
  effective_at_ms: number
  mode: 'off' | 'covered' | 'closing'
  coverage_blocked?: boolean
  event_id?: string
  evidence_state?: 'ok' | 'gap' | 'review'
}

export function isCovered(quality?: GroupQuality) {
  // This flag affects current offers only. An event under review by itself
  // does not revoke coverage, and past receipts remain independently readable.
  return (
    !quality?.coverage_blocked &&
    (quality?.mode === 'covered' || quality?.mode === 'closing')
  )
}

const decimal = z
  .string()
  .regex(/^(0|[1-9][0-9]{0,18})$/)
  .refine(
    (value) =>
      value.length < 19 ||
      (value.length === 19 && value <= '9223372036854775807')
  )
const positive = decimal.refine((value) => value !== '0')
const notificationId = z.string().regex(/^[a-zA-Z0-9_-]{1,40}$/)
export const receiptId = z.string().regex(/^[a-zA-Z0-9_-]{1,80}$/)
export const qualitySearch = z.object({
  quality_notification_id: notificationId.optional().catch(undefined),
  quality_delivery_day: z.iso.date().optional().catch(undefined),
  quality_revision: positive.optional().catch(undefined),
  statement_id: receiptId.optional().catch(undefined),
  charge_id: receiptId.optional().catch(undefined),
  quality: z
    .enum(['statements', 'charges', 'notifications'])
    .optional()
    .catch(undefined),
  quality_day: z.iso.date().optional().catch(undefined),
  quality_item_page: z
    .number()
    .int()
    .positive()
    .max(1000000)
    .optional()
    .catch(undefined),
  quality_page: z
    .number()
    .int()
    .positive()
    .max(1000000)
    .optional()
    .catch(undefined),
  quality_state: z
    .enum(['pending', 'credited', 'review', 'excluded', 'awaiting_charge'])
    .optional()
    .catch(undefined),
})
export type ReceiptSearch = z.infer<typeof qualitySearch>
export const qualityRef = z.object({
  charge_id: receiptId.optional(),
  statement_id: receiptId.optional(),
  state: z.string(),
  refunded_quota: z.union([z.string(), z.number()]).optional(),
})
export type QualityReference = z.infer<typeof qualityRef>

export type QualityProbe = {
  model: string
  checked_at_ms: number
  status: string
  answer?: string
  reason?: string
  rule_version: string
  event?: {
    event_id: string
    start_at_ms: number
    end_at_ms?: number
    evidence_state: string
  }
  statement_id?: string
}
export type Amount = string | number | null
export type Statement = {
  statement_id: string
  state: string
  day: string
  due_at_ms?: number
  last_credited_at_ms?: number
  credited_count: number
  review_count: number
  pending_quota: Amount
  refunded_quota: Amount
  destinations?: Record<string, Amount>
  event_ids?: string[]
  supplemental_batches?: string[]
  revision: string
}
export type Charge = {
  charge_id: string
  statement_id?: string
  group_key?: string
  request_id: string
  model: string
  source: string
  event_id?: string
  event?: {
    start_probe_id?: string
    end_probe_id?: string
    start_at_ms: number
    end_at_ms?: number
    evidence_state: string
  }
  key_review_reason?: string
  policy_version?: string
  sent_at_ms: number
  charged_quota: Amount
  other_refunded_quota: Amount
  pending_quota: Amount
  refunded_quota: Amount
  net_quota: Amount
  key_restored_quota: Amount
  state: string
  reason?: string
  credits?: {
    destination: string
    quota: Amount
    credited_at_ms: number
    credit_id: string
  }[]
}
export type Notice = {
  id: string
  revision: string
  read_revision: string
  delivery_day: string
  statement_ids?: string[]
  credited_quota: Amount
  review_count: number
}
export type Page<T> = {
  items: T[] | null
  total: number
  page: number
  page_size: number
  unread_count?: number
}

const destination = z.enum(['wallet', 'membership', 'subscription'])
export type Destination = z.infer<typeof destination>
const count = z.number().int().nonnegative()
const timestamp = z.number().int().positive().max(8640000000000000)
const receipt = z.object({
  id: notificationId,
  delivery_day: z.iso.date(),
  revision: positive,
  read_revision: decimal,
  credited_quota: positive,
  credited_count: count.positive(),
  destinations: z.object({
    wallet: decimal,
    membership: decimal,
    subscription: decimal,
  }),
  last_credited_at_ms: timestamp,
  day: z.iso.date().nullable(),
  statement_id: receiptId.nullable(),
  full_refund: z.boolean(),
})
const pending = z.object({
  day: z.iso.date(),
  statement_id: receiptId,
  due_at_ms: timestamp,
  pending_quota: positive,
  pending_count: count.positive(),
})
export const overviewSchema = z
  .object({
    as_of_ms: timestamp,
    coverage_active: z.boolean(),
    settlement_paused: z.boolean(),
    settlement_time: z.string().regex(/^([01]\d|2[0-3]):[0-5]\d$/),
    unread_count: count,
    review_count: count,
    lifetime: z.object({ credited_quota: decimal, credited_count: count }),
    receipt: receipt.nullable(),
    pending: pending.nullable(),
  })
  .refine(({ receipt: r, unread_count, lifetime }) => {
    // Zod can still run refinements after a nested string failed validation.
    if (
      r &&
      ![
        lifetime.credited_quota,
        r.read_revision,
        r.revision,
        r.credited_quota,
        ...Object.values(r.destinations),
      ].every((n) => /^\d{1,19}$/.test(n))
    ) {
      return false
    }
    if ((lifetime.credited_count === 0) !== (lifetime.credited_quota === '0')) {
      return false
    }
    if (!r) return unread_count === 0
    return (
      unread_count > 0 &&
      BigInt(r.read_revision) < BigInt(r.revision) &&
      Boolean(r.day) === Boolean(r.statement_id) &&
      lifetime.credited_count >= r.credited_count &&
      BigInt(lifetime.credited_quota) >= BigInt(r.credited_quota) &&
      Object.values(r.destinations).reduce((sum, x) => sum + BigInt(x), 0n) ===
        BigInt(r.credited_quota)
    )
  })
export type Overview = z.infer<typeof overviewSchema>
export type OverviewReceipt = z.infer<typeof receipt>
export type OverviewPending = z.infer<typeof pending>

const creditItem = z.object({
  charge_id: receiptId,
  statement_id: receiptId,
  day: z.iso.date(),
  delivery_day: z.iso.date(),
  source: destination,
  model: z.string(),
  request_id: z.string(),
  sent_at_ms: timestamp,
  charged_quota: positive,
  other_refunded_quota: decimal,
  refunded_quota: positive,
  net_quota: decimal,
  credits: z
    .array(
      z.object({
        credit_id: receiptId,
        destination,
        quota: positive,
        credited_at_ms: timestamp,
      })
    )
    .min(1),
})
export type CreditItem = z.infer<typeof creditItem>
export type CreditPage = Page<CreditItem> & { items: CreditItem[] }
export const creditPageSchema = z.object({
  page: count.positive().max(1000000),
  page_size: count.positive().max(100),
  total: count,
  items: z.array(creditItem).max(100),
})

export type ReceiptNotice = Pick<Notice, 'id' | 'delivery_day' | 'revision'>
export function noticeSearch(n: ReceiptNotice): ReceiptSearch {
  return {
    quality: 'notifications',
    quality_delivery_day: n.delivery_day,
    quality_revision: n.revision,
    quality_notification_id: n.id,
  }
}
export function selectedNotice(
  search: ReceiptSearch
): ReceiptNotice | undefined {
  const {
    quality,
    quality_delivery_day: delivery_day,
    quality_notification_id: id,
    quality_revision: revision,
  } = search
  return quality === 'notifications' && id && delivery_day && revision
    ? { id, delivery_day, revision }
    : undefined
}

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

const receiptId = z.string().regex(/^[a-zA-Z0-9_-]{1,80}$/)
export const qualitySearch = z.object({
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

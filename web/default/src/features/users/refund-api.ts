import { z } from 'zod'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

const quota = z.string().regex(/^\d+$/)
const id = z.union([z.string(), z.number().int().safe()]).transform(String)
const amount = z.object({
  currency: z.string().regex(/^[A-Z]{3}$/),
  amount_minor: quota,
  exponent: z.number().int().min(0).max(6),
})
const feeFields = {
  fee_rate_bps: z.number().int().min(0).max(10000).optional(),
  gross_totals: z.array(amount).nullish(),
  fee_totals: z.array(amount).nullish(),
}
const actions = z
  .array(z.string())
  .nullish()
  .transform((v) => v ?? [])
const item = z.object({
  item_id: id.optional(),
  top_up_id: id.nullish(),
  redemption_id: z
    .union([z.string().regex(/^[1-9]\d*$/), z.number().int().positive().safe()])
    .transform(String)
    .nullish(),
  redemption_estimate: z
    .object({
      online_price: amount,
      regular_usage: amount,
      refund: amount,
    })
    .nullish(),
  trade_no: z.string().optional(),
  provider: z.string().optional(),
  transaction_id: z.string().optional(),
  provider_account: z.string().optional(),
  environment: z.string().optional(),
  source_kind: z.string(),
  clear_quota: quota,
  credited_quota: quota.nullish(),
  consumed_quota: quota.nullish(),
  price_numerator: z.string().nullish(),
  price_denominator: z.string().nullish(),
  paid: amount.nullish(),
  occupied: amount.nullish(),
  gross_refund: amount.nullish(),
  fee: amount.nullish(),
  refund: amount.nullish(),
  rebate_kind: z.string().nullish(),
  eligible_quota: quota.nullish(),
  held_quota: quota.nullish(),
  waived_quota: quota.nullish(),
  state: z.string().optional(),
  version: z.number().int().safe().optional(),
  claimed_by: id.nullish(),
  evidence_ref: z.string().optional(),
  allowed_actions: actions,
})
const summary = z.object({
  eligible_quota: quota,
  held_quota: quota,
  waived_quota: quota,
})
const quoteSchema = z.object({
  quote_token: z.string(),
  quote_digest: z.string(),
  expires_at: z.number().int(),
  confirmable: z.boolean(),
  clear_quota: quota,
  wallet_balance_quota: z
    .string()
    .regex(/^-?\d+$/)
    .optional(),
  historical_orders: z
    .array(
      z.object({
        top_up_id: id,
        trade_no: z.string(),
        paid: amount.nullish(),
        credited_quota: quota.nullish(),
        blockers: z.array(z.string()).nullish(),
      })
    )
    .nullish(),
  cash_totals: z.array(amount).nullable(),
  ...feeFields,
  redemption_estimate_totals: z.array(amount).nullish(),
  blockers: z
    .array(
      z.object({
        code: z.string(),
        top_up_id: id.nullish(),
        trade_no: z.string().optional(),
      })
    )
    .nullable(),
  items: z.array(item).nullable(),
  rebate_summary: summary.nullish(),
})
const record = z.object({
  refund_id: id,
  user_id: id,
  state: z.string(),
  reason: z.string(),
  version: z.number().int().safe(),
  cleared_at: z.number().int().nullish(),
  created_at: z.number().int(),
  clear_quota: quota,
  items: z.array(item).nullish(),
  cash_totals: z.array(amount).nullish(),
  ...feeFields,
  paid_totals: z.array(amount).nullish(),
  rebate_sync: z.string().nullish(),
  invoice_state: z.string().nullish(),
  allowed_actions: actions,
})
const list = z.object({
  items: z.array(record).nullable(),
  total: z.number().int().nonnegative(),
})
export type RefundQuote = z.infer<typeof quoteSchema>
export type RefundCase = z.infer<typeof record>
export type RefundItem = z.infer<typeof item>
export type RefundListFilter = {
  p?: number
  page_size?: number
  refund_id?: string
  trade_no?: string
  state?: string
  operation_key?: string
}

const root = (userId: number) => `/api/user/${userId}/refunds`
export async function listRefunds(
  userId: number,
  params: RefundListFilter,
  signal?: AbortSignal
) {
  const response = await api.get(root(userId), {
    params,
    signal,
    disableDuplicate: true,
  })
  return list.parse(requireServerSuccess(response.data).data)
}
export async function loadRefund(
  userId: number,
  refundId: string,
  signal?: AbortSignal
) {
  const response = await api.get(
    `${root(userId)}/${encodeURIComponent(refundId)}`,
    { signal, disableDuplicate: true }
  )
  return record.parse(requireServerSuccess(response.data).data)
}
export async function quoteRefund(userId: number, signal?: AbortSignal) {
  const response = await api.post(
    `${root(userId)}/quote`,
    {},
    { signal, disableDuplicate: true }
  )
  return quoteSchema.parse(requireServerSuccess(response.data).data)
}
export function normalizeRefundReason(input: string) {
  return input.replaceAll('\r\n', '\n').replaceAll(/^[\t-\r ]+|[\t-\r ]+$/g, '')
}
export function validRefundReason(input: string) {
  const chars = [...normalizeRefundReason(input)]
  return (
    chars.length > 0 &&
    chars.length <= 500 &&
    chars.every((c) => c === '\n' || !/\p{Cc}/u.test(c))
  )
}
export async function refundReasonDigest(reason: string) {
  const bytes = new TextEncoder().encode(normalizeRefundReason(reason))
  const hash = await crypto.subtle.digest('SHA-256', bytes)
  return Array.from(new Uint8Array(hash), (byte) =>
    byte.toString(16).padStart(2, '0')
  ).join('')
}
export async function confirmRefund(
  userId: number,
  quote: RefundQuote,
  reason: string,
  key: string,
  proof: string
) {
  const response = await api.post(
    root(userId),
    { quote_token: quote.quote_token, reason: normalizeRefundReason(reason) },
    {
      headers: { 'Idempotency-Key': key, 'X-Security-Proof': proof },
      singleUseAuthorization: true,
    }
  )
  return record.parse(requireServerSuccess(response.data).data)
}
export async function refundAction(
  userId: number,
  path: string,
  input: Record<string, unknown>,
  key: string
) {
  const response = await api.post(`${root(userId)}/${path}`, input, {
    headers: { 'Idempotency-Key': key, 'Content-Type': 'application/json' },
  })
  requireServerSuccess(response.data)
}

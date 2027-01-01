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
import axios from 'axios'
import { z } from 'zod'

import { api } from '@/lib/api'

import type {
  PaymentCheckout,
  PaymentHistory,
  PaymentOrder,
  PaymentOrderResult,
  PaymentQuote,
  PaymentQuoteRequest,
  PaymentStatusGroup,
  WalletState,
} from './payment-flow-types'

const decimal = z.string().regex(/^\d+$/)
const WALLET_REQUEST_TIMEOUT_MS = 20_000

const money = z.object({
  amount_minor: decimal,
  currency: z.string().regex(/^[A-Z]{3}$/),
  exponent: z.number().int().min(0).max(12),
})
const creditDisplay = z.object({ amount: z.string(), unit: z.string() })
const orderSchema = z.object({
  trade_no: z.string().min(1),
  version: decimal,
  display_status: z.enum([
    'creating',
    'pending',
    'payment_processing',
    'cancel_processing',
    'expiry_processing',
    'review_required',
    'credit_review',
    'success',
    'cancelled',
    'expired',
    'ended',
    'timed_out',
    'failed',
    'unavailable',
  ]),
  status_group: z.enum([
    'all',
    'pending',
    'processing',
    'review',
    'completed',
    'closed',
  ]),
  allowed_actions: z.array(
    z.enum([
      'resume',
      'cancel',
      'end',
      'reconcile',
      'contact_support',
      'acknowledge',
    ])
  ),
  expected_payment: money.nullable(),
  payable_payment: money.nullable(),
  pricing_mode: z.enum(['fixed', 'channel_adjusted', 'unknown']),
  pricing_notice_code: z.string().nullable(),
  credited_quota: decimal.nullable(),
  credit_display: creditDisplay.nullable(),
  campaign: z
    .object({
      version: z.string().min(1),
      name: z.string().min(1),
      rate_bps: z.number().int().min(1).max(9999),
      regular_minor: decimal,
      saved_minor: decimal,
      ends_at: z.number().int(),
    })
    .optional(),
  promotion: z
    .object({
      mode: z.literal('bonus'),
      bonus_bps: z.number().int().min(0).max(10_000),
      base_quota: decimal,
      bonus_quota: decimal,
      base_credit_display: creditDisplay,
      bonus_credit_display: creditDisplay,
    })
    .optional(),
  payment_provider: z.string(),
  payment_method: z.string(),
  payment_state: z.enum(['notification_received', 'confirmed']).optional(),
  created_at: z.number(),
  deadline_at: z.number().nullable(),
  deadline_source: z.enum(['provider', 'local_policy', 'unknown']),
  close_reason: z.enum(['user_cancel', 'timeout']).nullable(),
  closed_at: z.number().nullable(),
  local_end_reason: z.enum(['user_ended', 'timeout']).nullable().optional(),
  local_ended_at: z.number().nullable().optional(),
  completed_at: z.number().nullable(),
  last_checked_at: z.number().nullable(),
  reason_code: z.string().nullable(),
  received_payment: money.nullable(),
  review: z
    .object({
      reason_code: z.string(),
      owner_label: z.string(),
      last_checked_at: z.number().nullable(),
    })
    .nullable(),
  legacy_display: z
    .object({ amount: z.string().nullable(), money: z.string().nullable() })
    .nullable(),
  timeline: z
    .array(
      z.object({
        event_type: z.string(),
        occurred_at: z.number(),
        summary_code: z.string(),
      })
    )
    .optional(),
  user_id: z.number().optional(),
  review_owner: z.string().nullable().optional(),
  receipts: z
    .array(
      z.object({
        id: decimal,
        payment: money,
        paid_at: z.number().nullable(),
        received_at: z.number(),
        verification_status: z.string(),
        processing_status: z.string(),
        exception_reason: z.string().nullable(),
        review_owner: z.string().nullable(),
        evidence_source: z.string(),
      })
    )
    .optional(),
})
export const walletStateSchema = z
  .object({
    flow: z.object({
      id: z.string().nullable(),
      revision: decimal,
      phase: z.enum([
        'idle',
        'creating',
        'order',
        'processing',
        'review',
        'result',
      ]),
      order: orderSchema.nullable(),
    }),
    can_create: z.boolean(),
    create_block_reason_code: z.string().nullable(),
    other_unfinished_count: z.number().int().nonnegative(),
    server_time: z.number(),
  })
  .refine((state) =>
    state.flow.phase === 'idle'
      ? state.flow.order === null && state.flow.id === null
      : state.flow.order !== null && state.flow.id !== null && !state.can_create
  )

export class WalletPaymentError extends Error {
  readonly status?: number
  readonly retryAt?: number
  readonly rateLimitScope?: string
  readonly response?: { status: number }

  constructor(
    public code: string,
    public wallet?: WalletState,
    details?: {
      status?: number
      retryAt?: number
      rateLimitScope?: string
      cause?: unknown
    }
  ) {
    super(code, { cause: details?.cause })
    this.status = details?.status
    this.retryAt = details?.retryAt
    this.rateLimitScope = details?.rateLimitScope
    if (details?.status) this.response = { status: details.status }
  }
}

export function walletRequestRetryAt(
  error: unknown,
  observedAt = Date.now()
): number | undefined {
  let retryAt: number | undefined
  if (error instanceof WalletPaymentError && error.status === 429) {
    retryAt = error.retryAt
  } else if (
    axios.isAxiosError<{ retry_after_seconds?: unknown }>(error) &&
    error.response?.status === 429
  ) {
    const seconds = error.response.data?.retry_after_seconds
    const header = error.response.headers?.['retry-after']
    if (
      typeof seconds === 'number' &&
      Number.isFinite(seconds) &&
      seconds >= 0
    ) {
      retryAt = observedAt + seconds * 1000
    } else if (typeof header === 'string' && /^\d+$/.test(header)) {
      retryAt = observedAt + Number(header) * 1000
    } else if (typeof header === 'string') {
      retryAt = Date.parse(header)
    }
  }
  return retryAt !== undefined &&
    Number.isFinite(retryAt) &&
    Math.abs(retryAt) <= 8_640_000_000_000_000
    ? retryAt
    : undefined
}

// New lifecycle APIs deliberately never fall back to unguarded legacy /pay.
async function paymentRequest<T>(
  method: 'get' | 'post',
  path: string,
  body?: unknown,
  signal?: AbortSignal,
  headers?: Record<string, string>
): Promise<T> {
  let payload: { success?: boolean; code?: string; data?: T; message?: string }
  try {
    const response = await api.request({
      method,
      url: path,
      data: body,
      signal,
      headers,
      skipBusinessError: true,
    } as Parameters<typeof api.request>[0])
    payload = response.data
  } catch (error) {
    if (axios.isAxiosError(error) && error.response) {
      const data = error.response.data ?? {}
      const parsed = walletStateSchema.safeParse(data.data?.wallet)
      throw new WalletPaymentError(
        typeof data.code === 'string' ? data.code : 'WALLET_STATE_UNAVAILABLE',
        parsed.success ? parsed.data : undefined,
        {
          status: error.response.status,
          retryAt: walletRequestRetryAt(error),
          rateLimitScope:
            typeof data.rate_limit_scope === 'string'
              ? data.rate_limit_scope
              : undefined,
          cause: error,
        }
      )
    }
    throw error
  }
  if (!payload?.success || payload.data === undefined) {
    const parsed = walletStateSchema.safeParse(
      (payload?.data as { wallet?: unknown } | undefined)?.wallet
    )
    throw new WalletPaymentError(
      payload?.code ?? 'WALLET_STATE_UNAVAILABLE',
      parsed.success ? parsed.data : undefined
    )
  }
  return payload.data
}

async function boundedPaymentRequest<T>(
  method: 'get' | 'post',
  path: string,
  body?: unknown,
  signal?: AbortSignal
): Promise<T> {
  if (signal?.aborted) return paymentRequest<T>(method, path, body, signal)

  const controller = new AbortController()
  const cancel = () => controller.abort(signal?.reason)
  signal?.addEventListener('abort', cancel, { once: true })
  const timer = setTimeout(() => {
    controller.abort(
      new DOMException('Wallet request timed out', 'TimeoutError')
    )
  }, WALLET_REQUEST_TIMEOUT_MS)

  try {
    return await paymentRequest<T>(method, path, body, controller.signal)
  } finally {
    clearTimeout(timer)
    signal?.removeEventListener('abort', cancel)
  }
}

export async function restoreWalletPayment(
  tradeNo?: string,
  signal?: AbortSignal
) {
  return walletStateSchema.parse(
    await boundedPaymentRequest<WalletState>(
      'post',
      '/api/user/topup/current/restore',
      tradeNo ? { trade_no: tradeNo } : {},
      signal
    )
  )
}
export async function getWalletPayment(signal?: AbortSignal) {
  return walletStateSchema.parse(
    await boundedPaymentRequest<WalletState>(
      'get',
      '/api/user/topup/current',
      undefined,
      signal
    )
  )
}
export async function quoteWalletPayment(
  request: PaymentQuoteRequest,
  signal?: AbortSignal
) {
  const quote = await boundedPaymentRequest<PaymentQuote>(
    'post',
    '/api/user/topup/quote',
    request,
    signal
  )
  const schema = orderSchema
    .pick({
      expected_payment: true,
      payable_payment: true,
      pricing_mode: true,
      pricing_notice_code: true,
      credited_quota: true,
      credit_display: true,
      campaign: true,
      promotion: true,
      payment_provider: true,
      payment_method: true,
    })
    .extend({
      refund_terms: z
        .object({
          version: z.string().min(1),
          fee_rate_bps: z.number().int().min(0).max(10000).optional(),
          price_numerator: z.string().regex(/^\d+$/),
          price_denominator: z.string().regex(/^[1-9]\d*$/),
          currency: z.string().regex(/^[A-Z]{3}$/),
          currency_exponent: z.number().int().min(0).max(6),
        })
        .nullish(),
      quote_token: z.string().min(1),
      expires_at: z.number(),
      server_time: z.number(),
    })
  return schema
    .refine((value) => {
      if (!request.paid_minor) return !value.campaign
      const cash = value.payable_payment
      return (
        !!value.campaign &&
        !value.promotion &&
        !!value.refund_terms &&
        value.campaign.version === request.campaign_version &&
        value.payment_provider === 'epay' &&
        value.payment_method === request.payment_method &&
        value.pricing_mode === 'fixed' &&
        cash?.currency === 'CNY' &&
        cash.exponent === 2 &&
        cash.amount_minor === request.paid_minor &&
        value.expected_payment?.amount_minor === cash.amount_minor &&
        value.expected_payment.currency === 'CNY' &&
        value.expected_payment.exponent === 2 &&
        !!value.credit_display &&
        /^\d+(?:\.\d+)?$/.test(value.credit_display.amount) &&
        BigInt(value.campaign.regular_minor) -
          BigInt(value.campaign.saved_minor) ===
          BigInt(cash.amount_minor) &&
        value.server_time < value.expires_at &&
        value.expires_at <= value.campaign.ends_at
      )
    })
    .refine(
      (value) =>
        value.pricing_mode !== 'unknown' &&
        value.expected_payment !== null &&
        value.credited_quota !== null &&
        BigInt(value.credited_quota) > 0n &&
        (!value.promotion ||
          (value.payment_provider === 'epay' &&
            value.payment_method === 'alipay' &&
            value.credit_display !== null &&
            BigInt(value.promotion.base_quota) > 0n &&
            BigInt(value.promotion.base_quota) +
              BigInt(value.promotion.bonus_quota) ===
              BigInt(value.credited_quota) &&
            value.promotion.base_credit_display.unit ===
              value.credit_display.unit &&
            value.promotion.bonus_credit_display.unit ===
              value.credit_display.unit))
    )
    .parse(quote)
}
export async function createWalletPayment(
  quoteToken: string,
  revision: string,
  key: string
) {
  const result = await paymentRequest<PaymentOrderResult>(
    'post',
    '/api/user/topup/orders',
    { quote_token: quoteToken, expected_flow_revision: revision },
    undefined,
    { 'Idempotency-Key': key }
  )
  return {
    wallet: walletStateSchema.parse(result.wallet),
    order: orderSchema.parse(result.order),
  }
}
export async function resumeWalletPayment(
  order: PaymentOrder,
  wallet: WalletState
) {
  const result = await paymentRequest<{
    wallet: WalletState
    checkout: PaymentCheckout | null
  }>(
    'post',
    `/api/user/topup/orders/${encodeURIComponent(order.trade_no)}/resume`,
    { flow_id: wallet.flow.id, flow_revision: wallet.flow.revision }
  )
  const checkout = z
    .discriminatedUnion('kind', [
      z.object({ kind: z.literal('url'), url: z.string() }),
      z.object({
        kind: z.literal('form'),
        method: z.literal('POST'),
        action: z.string(),
        fields: z.record(z.string(), z.string()),
      }),
    ])
    .nullable()
    .parse(result.checkout)
  return { wallet: walletStateSchema.parse(result.wallet), checkout }
}
export async function actOnWalletOrder(
  order: PaymentOrder,
  action: 'cancel' | 'end' | 'reconcile' | 'admin-reconcile',
  reason?: string
) {
  let body: unknown = {}
  if (action === 'cancel' || action === 'end') {
    body = { expected_order_version: order.version }
  }
  if (action === 'admin-reconcile') body = { reason }
  const result = await paymentRequest<PaymentOrderResult>(
    'post',
    `/api/user/topup/orders/${encodeURIComponent(order.trade_no)}/${action}`,
    body
  )
  return {
    wallet: walletStateSchema.parse(result.wallet),
    order: orderSchema.parse(result.order),
  }
}
export async function acknowledgeWalletPayment(wallet: WalletState) {
  return walletStateSchema.parse(
    await paymentRequest<WalletState>(
      'post',
      '/api/user/topup/current/acknowledge',
      {
        flow_id: wallet.flow.id,
        flow_revision: wallet.flow.revision,
        trade_no: wallet.flow.order?.trade_no,
      }
    )
  )
}
export async function getWalletOrder(
  tradeNo: string,
  admin = false,
  signal?: AbortSignal
) {
  const result = await boundedPaymentRequest<{
    wallet: WalletState
    order: PaymentOrder
  }>(
    'get',
    `/api/user/topup/orders/${encodeURIComponent(tradeNo)}${admin ? '/admin' : ''}`,
    undefined,
    signal
  )
  return {
    wallet: walletStateSchema.parse(result.wallet),
    order: orderSchema.parse(result.order),
  }
}
export async function listWalletOrders(
  options: {
    admin: boolean
    page: number
    pageSize: number
    keyword: string
    exactTradeNo: string
    status: PaymentStatusGroup
    scope: 'wallet' | 'unfinished' | 'all'
    paymentFollowUp?: boolean
  },
  signal?: AbortSignal
) {
  const params = new URLSearchParams({
    p: String(options.page),
    page_size: String(options.pageSize),
    status_group: options.status,
    scope: options.scope,
  })
  if (options.exactTradeNo) params.set('exact_trade_no', options.exactTradeNo)
  else if (options.keyword) params.set('keyword', options.keyword)
  if (options.admin && options.paymentFollowUp) {
    params.set('payment_follow_up', 'true')
  }
  const result = await paymentRequest<PaymentHistory>(
    'get',
    `/api/user/topup${options.admin ? '' : '/self'}?${params}`,
    undefined,
    signal
  )
  if (
    !Array.isArray(result.items) ||
    !Number.isSafeInteger(result.total) ||
    !result.counts
  ) {
    throw new WalletPaymentError('WALLET_STATE_UNAVAILABLE')
  }
  return {
    ...result,
    items: result.items.map((item) => orderSchema.parse(item)),
  }
}

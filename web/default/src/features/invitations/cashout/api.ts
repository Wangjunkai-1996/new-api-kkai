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
import { nanoid } from 'nanoid'
import { z } from 'zod'

import { api } from '@/lib/api'

export const cashoutUserPath = '/api/invitation-cashouts'
export const cashoutAdminPath = '/api/admin/invitation-cashouts'

const id = z.string().min(1)
const version = z.number().int().positive()
const minor = z.number().int().nonnegative()
const timestamp = z.iso.datetime({ offset: true })
const channel = z.enum(['wechat', 'alipay'])
export const cashStatusSchema = z.enum([
  'pending_review',
  'awaiting_payment',
  'paying',
  'reconciling',
  'paid',
  'withdrawn',
  'rejected',
  'closed_unpaid',
])

export type CashoutStatus = z.infer<typeof cashStatusSchema>
export type CashoutChannel = z.infer<typeof channel>
export type SettlementMethod = 'balance' | 'cash' | 'sales_external'

export const cashQuoteSchema = z
  .object({
    quoteId: id,
    quoteVersion: version,
    policyVersion: id,
    recordCount: version,
    creditDisplay: z.string(),
    currency: z.literal('CNY'),
    grossMinor: minor,
    deductionMinor: minor,
    cashMinor: version,
    channels: z.array(channel).min(1),
    expiresAt: timestamp,
  })
  .refine(
    (quote) => quote.grossMinor - quote.deductionMinor === quote.cashMinor
  )
export type CashQuote = z.infer<typeof cashQuoteSchema>
export const cashPreviewSchema = z.object({
  recordCount: minor.optional().default(0),
  cashMinor: minor.optional().default(0),
  reasonCode: z
    .string()
    .nullish()
    .transform((v) => v ?? undefined),
  retryAt: timestamp.optional(),
})

export const cashoutProfileSchema = z.object({
  profileId: id,
  profileVersion: version,
  payeeNameMasked: id,
  expiresAt: timestamp.optional(),
})
export type CashoutProfile = z.infer<typeof cashoutProfileSchema>

export const cashoutCapabilitiesSchema = z.object({
  canApply: z.boolean(),
  hasCashHistory: z.boolean(),
  channels: z.array(channel),
  policyVersion: z.string(),
  noticeVersion: z.string(),
  notice: z.string().optional(),
  reasonCode: z
    .string()
    .nullish()
    .transform((v) => v ?? undefined),
  retryAt: timestamp.optional(),
})
export type CashoutCapabilities = z.infer<typeof cashoutCapabilitiesSchema>

export const cashoutAdminCapabilitiesSchema = z.object({
  canReview: z.boolean().optional(),
  canPay: z.boolean().optional(),
  canAudit: z.boolean().optional(),
  canConfigure: z.boolean().optional(),
  canReconcile: z.boolean().optional(),
  canClaim: z.boolean().optional(),
  canList: z.boolean().optional(),
})

export const cashoutRowSchema = z.object({
  cashoutId: id,
  cashStatus: cashStatusSchema,
  channel,
  cashMinor: version,
  refundPaused: z.boolean(),
  publicReason: z.string().nullish(),
  settledAt: timestamp.nullish(),
})

export const cashoutCreatedSchema = z.object({
  cashoutId: id,
  cashStatus: cashStatusSchema,
  version,
  cashMinor: version,
})

const accountSchema = z.union([
  id,
  z.object({
    id: id.optional(),
    accountId: id.optional(),
    label: id.optional(),
    name: id.optional(),
  }),
])
export const cashoutDetailSchema = cashoutRowSchema.extend({
  version,
  createdAt: timestamp,
  userId: version.optional(),
  userName: z.string().nullish(),
  payeeNameMasked: z.string().nullish(),
  paidAt: timestamp.nullish(),
  verificationDigest: id.optional(),
  isOperator: z.boolean().optional(),
  reportedPaid: z.boolean().optional(),
  grossMinor: minor.optional(),
  deductionMinor: minor.optional(),
  creditDisplay: z.string().optional(),
  recordCount: version.optional(),
  riskNotes: z.array(z.string()).optional(),
  allowedActions: z.array(z.string()).optional(),
  closePending: z.boolean().optional(),
  attemptId: z.string().nullish(),
  account: accountSchema.or(z.literal('')).nullish(),
  accountId: id.nullish(),
  proofId: z.string().nullish(),
  proofVersion: minor.nullish(),
  receiptVersion: minor.nullish(),
  copyVersion: minor.nullish(),
  collectionExpiresAt: timestamp.nullish(),
  receiptImageState: z.enum(['published', 'processing', 'withheld']).optional(),
})
export type CashoutDetail = z.infer<typeof cashoutDetailSchema>
export const cashoutQueueSchema = z.object({
  items: z.array(
    cashoutRowSchema.extend({
      userId: version,
      userName: z.string().nullish(),
      createdAt: timestamp,
    })
  ),
  total: minor,
  page: version,
  pageSize: version,
  pendingCount: minor,
})
export const cashoutReceiptSchema = z.object({
  cashoutId: id,
  cashStatus: z.literal('paid'),
  channel,
  payeeNameMasked: id,
  cashMinor: version,
  currency: z.literal('CNY'),
  transactionId: id,
  paidAt: timestamp,
  settledAt: timestamp,
  receiptImageState: z.enum(['published', 'processing', 'withheld']),
})
export const cashoutFeedbackSchema = z.object({
  ticketId: z.union([id, version]),
  status: z.enum(['pending', 'accepted', 'completed', 'rejected']),
})
export const cashoutCollectionSchema = z.object({
  payeeName: id,
  account: accountSchema,
  expiresAt: timestamp.optional(),
})
export const cashoutAttemptSchema = cashoutDetailSchema.partial().extend({
  attemptId: id,
  expectedVersion: version.optional(),
  receipt: z
    .object({
      transactionId: id,
      paidMinor: version,
      paidAt: timestamp,
      receiptNo: id,
    })
    .nullish(),
})
const resultStatus = z.enum(['pending', 'succeeded', 'failed', 'unknown'])
const operationSchema = z.object({
  state: resultStatus,
  result: z.unknown().optional(),
})
export type CashoutOperation = z.infer<typeof operationSchema>

const errorEnvelope = z.object({
  success: z.boolean(),
  code: z.string().optional(),
  data: z.unknown().optional(),
})

export class CashoutError extends Error {
  constructor(
    public status: number,
    public code?: string
  ) {
    super(code || 'Cashout request failed')
  }
}

export function cashoutErrorStatus(error: unknown) {
  return error instanceof CashoutError ? error.status : undefined
}

function parseResponse<T>(raw: unknown, schema: z.ZodType<T>): T {
  const envelope = errorEnvelope.safeParse(raw)
  if (!envelope.success) throw new CashoutError(502)
  if (!envelope.data.success) throw new CashoutError(400, envelope.data.code)
  const result = schema.safeParse(envelope.data.data)
  if (!result.success) throw new CashoutError(502)
  return result.data
}

function normalizeError(error: unknown): never {
  if (!axios.isAxiosError(error)) throw error
  const body = errorEnvelope.safeParse(error.response?.data)
  throw new CashoutError(error.response?.status ?? 0, body.data?.code)
}

export const cashoutPath = (base: string, id: string, action?: string) =>
  `${base}/${encodeURIComponent(id)}${action ? `/${action}` : ''}`

export async function readCashout<T>(
  path: string,
  schema: z.ZodType<T>,
  signal?: AbortSignal,
  params?: object
): Promise<T> {
  try {
    const response = await api.get<unknown>(path, {
      signal,
      params,
      timeout: 15_000,
      disableDuplicate: true,
      skipErrorHandler: true,
      skipBusinessError: true,
    })
    return parseResponse(response.data, schema)
  } catch (error) {
    return normalizeError(error)
  }
}

export async function readCashoutImage(
  path: string,
  signal: AbortSignal,
  auditToken?: string
): Promise<{ blob: Blob; previewToken?: string }> {
  try {
    const response = await api.get<Blob>(path, {
      signal,
      timeout: 30_000,
      headers: auditToken ? { 'X-Cashout-Audit': auditToken } : undefined,
      responseType: 'blob',
      disableDuplicate: true,
      skipErrorHandler: true,
      skipBusinessError: true,
    })
    const blob = response.data
    if (
      !(blob instanceof Blob) ||
      !['image/png', 'image/jpeg'].includes(blob.type)
    ) {
      throw new CashoutError(415)
    }
    const token = response.headers?.['x-cashout-preview']
    return { blob, previewToken: typeof token === 'string' ? token : undefined }
  } catch (error) {
    return normalizeError(error)
  }
}

export async function postCashout<T>(
  path: string,
  body: FormData | object,
  schema: z.ZodType<T>,
  key = nanoid(),
  proof?: string,
  signal?: AbortSignal
): Promise<T> {
  try {
    const response = await api.post<unknown>(path, body, {
      signal,
      timeout: body instanceof FormData ? 60_000 : 30_000,
      skipErrorHandler: true,
      skipBusinessError: true,
      skipAuthRefresh: true,
      headers: {
        'Idempotency-Key': key,
        ...(proof ? { 'X-Security-Proof': proof } : {}),
      },
      singleUseAuthorization: Boolean(proof),
    })
    return parseResponse(response.data, schema)
  } catch (error) {
    return normalizeError(error)
  }
}

export async function checkCashoutOperation(
  base: string,
  key: string,
  signal: AbortSignal,
  manual: boolean
) {
  const path = `${base}/operations/${encodeURIComponent(key)}`
  const operation = await readCashout(path, operationSchema, signal)
  // Only an explicit result check can seal an operation that never arrived.
  if (!manual || operation.state !== 'unknown' || signal.aborted) {
    return operation
  }
  return postCashout(
    `${path}/resolve`,
    {},
    operationSchema,
    key,
    undefined,
    signal
  )
}

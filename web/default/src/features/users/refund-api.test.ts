import { afterEach, expect, it, vi } from 'vitest'

import { hasSamePaymentTerms } from '@/features/wallet/lib/payment-flow'
import type { PaymentQuote } from '@/features/wallet/payment-flow-types'
import { api } from '@/lib/api'

import {
  confirmRefund,
  normalizeRefundReason,
  quoteRefund,
  refundReasonDigest,
  validRefundReason,
} from './refund-api'

afterEach(() => vi.restoreAllMocks())
it('keeps cash and wallet units exact and sends only server quote proof plus normalized reason', async () => {
  const cash = {
    amount_minor: '9007199254740993',
    currency: 'CNY',
    exponent: 2,
  }
  const q = {
    quote_token: 'token',
    quote_digest: 'digest',
    expires_at: 1800000000,
    confirmable: true,
    clear_quota: '9007199254740995',
    cash_totals: [cash],
    items: [],
    blockers: [],
    rebate_summary: {
      eligible_quota: '50',
      held_quota: '0',
      waived_quota: '50',
    },
  }
  const result = {
    refund_id: 'r',
    user_id: 2,
    state: 'preparing',
    version: 1,
    reason: '退款',
    created_at: 1,
    clear_quota: q.clear_quota,
  }
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: true, data: q } })
    .mockResolvedValueOnce({ data: { success: true, data: result } })
  const quote = await quoteRefund(2)
  expect(quote.cash_totals).toEqual([cash])
  expect(quote.rebate_summary?.held_quota).toBe('0')
  await expect(
    confirmRefund(2, quote, ' 退款\r\n', 'key', 'proof')
  ).resolves.toMatchObject({ state: 'preparing', version: 1 })
  expect(post.mock.calls[1]).toEqual([
    '/api/user/2/refunds',
    { quote_token: 'token', reason: '退款' },
    {
      headers: { 'Idempotency-Key': 'key', 'X-Security-Proof': 'proof' },
      singleUseAuthorization: true,
    },
  ])
})
it('binds the same UTF-8 reason bytes as the server', async () => {
  expect(normalizeRefundReason(' \t客户\r\n退款\n')).toBe('客户\n退款')
  expect(await refundReasonDigest(' \t客户\r\n退款\n')).toBe(
    '9d6449699c308c34619a17751b2e929b7129c733b2108ceea055806dd0cbfba0'
  )
  expect(validRefundReason('a\tb')).toBe(false)
  expect(validRefundReason('😄'.repeat(500))).toBe(true)
  expect(validRefundReason('😄'.repeat(501))).toBe(false)
})
it('requires review when only refund terms changed', () => {
  const quote = {
    refund_terms: {
      version: 'v1',
      currency: 'CNY',
      currency_exponent: 2,
      price_numerator: '2',
      price_denominator: '5',
    },
  } satisfies Partial<PaymentQuote>
  expect(
    hasSamePaymentTerms(
      quote as PaymentQuote,
      {
        ...quote,
        refund_terms: { ...quote.refund_terms, price_numerator: '3' },
      } as PaymentQuote
    )
  ).toBe(false)
})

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
import { beforeEach, expect, it, vi } from 'vitest'

import {
  actOnWalletOrder,
  createWalletPayment,
  getWalletOrder,
  quoteWalletPayment,
  restoreWalletPayment,
  walletStateSchema,
  WalletPaymentError,
  getWalletPayment,
  walletRequestRetryAt,
} from './payment-flow-api'
import {
  alipayBonusPricing,
  campaignQuote,
  paymentOrder,
  paymentQuote,
  paymentWallet,
} from './payment-flow-fixtures'

const api = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('@/lib/api', () => ({ api }))
beforeEach(() => vi.resetAllMocks())
it('accepts a legitimate idle wallet with purchases disabled', () => {
  expect(
    walletStateSchema.parse(
      paymentWallet(null, {
        can_create: false,
        create_block_reason_code: 'PAYMENT_DISABLED',
      })
    ).can_create
  ).toBe(false)
  expect(
    walletStateSchema.safeParse(
      paymentWallet(paymentOrder(), { can_create: true })
    ).success
  ).toBe(false)
})
it('preserves separate operation order and latest wallet on creation replay', async () => {
  const old = paymentOrder({ trade_no: 'OLD-ORDER' }),
    current = paymentOrder({ trade_no: 'CURRENT-ORDER' })
  api.request.mockResolvedValue({
    data: {
      success: true,
      data: { order: old, wallet: paymentWallet(current) },
    },
  })
  const result = await createWalletPayment(
    'signed-quote',
    '9',
    'original-idempotency-key'
  )
  expect(result.order.trade_no).toBe('OLD-ORDER')
  expect(result.wallet.flow.order?.trade_no).toBe('CURRENT-ORDER')
  expect(api.request).toHaveBeenCalledWith(
    expect.objectContaining({
      url: '/api/user/topup/orders',
      headers: { 'Idempotency-Key': 'original-idempotency-key' },
      data: { quote_token: 'signed-quote', expected_flow_revision: '9' },
    })
  )
})
it('rejects missing new lifecycle support without trying an old purchase endpoint', async () => {
  api.request.mockResolvedValue({
    data: { success: false, code: 'WALLET_STATE_UNAVAILABLE' },
  })
  await expect(restoreWalletPayment()).rejects.toThrow(
    'WALLET_STATE_UNAVAILABLE'
  )
  expect(api.request).toHaveBeenCalledTimes(1)
  expect(api.request).toHaveBeenCalledWith(
    expect.objectContaining({ url: '/api/user/topup/current/restore' })
  )
})
it('reads the current wallet when the browser lacks AbortSignal.any', async () => {
  const wallet = paymentWallet()
  vi.stubGlobal('AbortSignal', { timeout: AbortSignal.timeout })
  try {
    api.request.mockResolvedValue({ data: { success: true, data: wallet } })

    await expect(
      getWalletPayment(new AbortController().signal)
    ).resolves.toEqual(wallet)
    expect(api.request).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ method: 'get', url: '/api/user/topup/current' })
    )
  } finally {
    vi.unstubAllGlobals()
  }
})
it('bounds wallet restore reads so a stalled recovery leaves the page retryable', async () => {
  vi.useFakeTimers()
  try {
    api.request.mockImplementation(
      ({ signal }: { signal: AbortSignal }) =>
        new Promise((_resolve, reject) => {
          signal.addEventListener('abort', () => reject(signal.reason), {
            once: true,
          })
        })
    )
    const rejected = expect(restoreWalletPayment()).rejects.toMatchObject({
      name: 'TimeoutError',
    })
    const [{ signal }] = api.request.mock.calls[0]
    vi.advanceTimersByTime(19_999)
    expect(signal.aborted).toBe(false)
    vi.advanceTimersByTime(1)
    await rejected
    expect(api.request).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        url: '/api/user/topup/current/restore',
      })
    )
  } finally {
    vi.useRealTimers()
  }
})
it('preserves the quoted refund fee for display before payment', async () => {
  const terms = {
    version: 'wallet-refund-v2',
    currency: 'CNY',
    currency_exponent: 2,
    price_numerator: '1',
    price_denominator: '5000',
    fee_rate_bps: 300,
  }
  api.request.mockResolvedValue({
    data: { success: true, data: { ...paymentQuote(), refund_terms: terms } },
  })
  const quote = await quoteWalletPayment({
    payment_provider: 'epay',
    payment_method: 'alipay',
    amount: '10',
  })
  expect(quote.refund_terms).toEqual(terms)
})
it('accepts only a matching, unexpired cash quote without a second promotion', async () => {
  const request = {
    payment_provider: 'epay',
    payment_method: 'alipay',
    paid_minor: '100',
    campaign_version: 'v1',
  }
  const signed = campaignQuote()
  api.request.mockResolvedValue({ data: { success: true, data: signed } })
  await expect(quoteWalletPayment(request)).resolves.toEqual(signed)
  await expect(
    quoteWalletPayment({ ...request, paid_minor: '101' })
  ).rejects.toThrow()
  await expect(
    quoteWalletPayment({ ...request, campaign_version: 'v2' })
  ).rejects.toThrow()
  for (const mismatch of [
    { campaign: undefined },
    { campaign: { ...signed.campaign, saved_minor: '19' } },
    { expires_at: signed.server_time },
    { expires_at: 1_790_002_000 },
    { promotion: alipayBonusPricing().promotion },
  ]) {
    api.request.mockResolvedValue({
      data: { success: true, data: { ...signed, ...mismatch } },
    })
    await expect(quoteWalletPayment(request)).rejects.toThrow()
  }
})
it('preserves the signed Alipay breakdown in quote and order responses', async () => {
  const price = alipayBonusPricing()
  const signed = paymentQuote(price)
  const order = paymentOrder(price)
  api.request
    .mockResolvedValueOnce({ data: { success: true, data: signed } })
    .mockResolvedValueOnce({
      data: { success: true, data: { order, wallet: paymentWallet(order) } },
    })
    .mockResolvedValueOnce({
      data: { success: true, data: { ...signed, credited_quota: '50000000' } },
    })
  const request = {
    payment_provider: 'epay',
    payment_method: 'alipay',
    amount: '100',
    promotion_capability: 1 as const,
  }
  await expect(quoteWalletPayment(request)).resolves.toEqual(signed)
  expect(api.request).toHaveBeenCalledWith(
    expect.objectContaining({ data: request })
  )
  await expect(
    createWalletPayment('signed-quote', '1', 'idempotency-key')
  ).resolves.toMatchObject({
    order: { credited_quota: price.credited_quota, promotion: price.promotion },
    wallet: { flow: { order: { promotion: price.promotion } } },
  })
  await expect(quoteWalletPayment(request)).rejects.toThrow()
})
it('does not allow an unknown legacy pricing snapshot to confirm a new quote', async () => {
  api.request.mockResolvedValue({
    data: {
      success: true,
      data: { ...paymentQuote(), pricing_mode: 'unknown' },
    },
  })
  await expect(
    quoteWalletPayment({
      payment_provider: 'epay',
      payment_method: 'alipay',
      amount: '10',
    })
  ).rejects.toThrow()
})
it('cancels an in-flight quote without retrying it', async () => {
  const query = new AbortController()
  const abort = new DOMException('Request cancelled', 'AbortError')
  api.request.mockImplementation(
    ({ signal }: { signal: AbortSignal }) =>
      new Promise((_resolve, reject) => {
        signal.addEventListener('abort', () => reject(signal.reason), {
          once: true,
        })
      })
  )
  const pending = quoteWalletPayment(
    { payment_provider: 'epay', payment_method: 'alipay', amount: '10' },
    query.signal
  )
  const rejected = expect(pending).rejects.toBe(abort)
  query.abort(abort)
  await rejected
  expect(api.request).toHaveBeenCalledTimes(1)
})

it.each([
  [15, undefined, 115_000],
  [undefined, '30', 130_000],
  [-1, '10', 110_000],
  [undefined, 'Thu, 01 Jan 1970 00:02:00 GMT', 120_000],
  [undefined, 'not-a-date', undefined],
  [Infinity, undefined, undefined],
  [1e99, undefined, undefined],
])(
  'parses reliable retry metadata from the original failure time (%s, %s)',
  (seconds, header, expected) => {
    const error = {
      isAxiosError: true,
      response: {
        status: 429,
        data: { retry_after_seconds: seconds },
        headers: { 'retry-after': header },
      },
    }
    expect(walletRequestRetryAt(error, 100_000)).toBe(expected)
    expect(
      walletRequestRetryAt(
        { ...error, response: { ...error.response, status: 500 } },
        100_000
      )
    ).toBeUndefined()
  }
)
it('preserves only whitelisted administrator payment evidence without losing receipt ID precision', async () => {
  const order = paymentOrder({
    receipts: [
      {
        id: '9223372036854775807',
        payment: { amount_minor: '1000', currency: 'CNY', exponent: 2 },
        paid_at: 1_790_000_000,
        received_at: 1_790_000_010,
        verification_status: 'verified',
        processing_status: 'credited',
        exception_reason: null,
        review_owner: null,
        evidence_source: 'provider_query',
      },
    ],
  })
  api.request.mockResolvedValue({
    data: {
      success: true,
      data: {
        wallet: paymentWallet(order),
        order: {
          ...order,
          receipts: [
            {
              ...order.receipts?.[0],
              transaction_id: 'private-provider-id',
              checkout_url: 'https://private.example/token',
            },
          ],
        },
      },
    },
  })
  const result = await getWalletOrder(order.trade_no, true)
  expect(result.order.receipts).toEqual(order.receipts)
  expect(result.order.receipts?.[0]).not.toHaveProperty('checkout_url')
  expect(result.order.receipts?.[0]).not.toHaveProperty('transaction_id')
})
it('ends a top-up using its order version while preserving the latest separate wallet flow', async () => {
  const ended = paymentOrder({
    display_status: 'ended',
    status_group: 'closed',
    allowed_actions: ['contact_support'],
    local_end_reason: 'user_ended',
    local_ended_at: 1_790_000_010,
  })
  const latest = paymentWallet(paymentOrder({ trade_no: 'CURRENT-ORDER' }))
  api.request.mockResolvedValue({
    data: { success: true, data: { order: ended, wallet: latest } },
  })
  const result = await actOnWalletOrder(paymentOrder(), 'end')
  expect(api.request).toHaveBeenCalledWith(
    expect.objectContaining({
      url: '/api/user/topup/orders/ORDER-1/end',
      data: { expected_order_version: '1' },
    })
  )
  expect(result.order.display_status).toBe('ended')
  expect(result.order.local_end_reason).toBe('user_ended')
  expect(result.wallet.flow.order?.trade_no).toBe('CURRENT-ORDER')
})

it.each([
  ['15', undefined, true],
  [undefined, 30, true],
  ['not-a-date', undefined, false],
])(
  'preserves HTTP 429 and only exposes a reliable cooldown (%s)',
  async (header, seconds, known) => {
    api.request.mockRejectedValue({
      isAxiosError: true,
      response: {
        status: 429,
        headers: { 'retry-after': header },
        data: {
          code: 'WALLET_RATE_LIMITED',
          rate_limit_scope: 'wallet_quote',
          retry_after_seconds: seconds,
        },
      },
    })
    try {
      await getWalletPayment()
      expect.fail('Expected throttled request to reject')
    } catch (error) {
      expect(error).toBeInstanceOf(WalletPaymentError)
      expect(error).toMatchObject({
        status: 429,
        response: { status: 429 },
        rateLimitScope: 'wallet_quote',
      })
      expect((error as WalletPaymentError).retryAt !== undefined).toBe(known)
    }
  }
)

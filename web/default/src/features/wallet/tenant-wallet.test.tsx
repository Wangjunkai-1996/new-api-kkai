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
import {
  onlineManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { useState } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { LifecycleWalletPage } from './lifecycle-wallet-page'
import { quoteWalletPayment, WalletPaymentError } from './payment-flow-api'
import {
  alipayBonusPricing,
  campaignQuote,
  paymentOrder,
  paymentQuote,
  paymentWallet,
} from './payment-flow-fixtures'
import type { TopupInfo, WalletPageProps } from './types'

function Wallet(
  props: Pick<
    WalletPageProps,
    'topupInfo' | 'presetAmounts' | 'topupLoading' | 'onRefreshTopupInfo'
  >
) {
  const [history, setHistory] = useState({ open: false, unfinished: false })
  return (
    <LifecycleWalletPage
      {...props}
      user={null}
      onRefreshUser={async () => undefined}
      historyOpen={history.open}
      historyUnfinished={history.unfinished}
      onHistoryOpenChange={(open, unfinished = false) =>
        setHistory({ open, unfinished })
      }
      writesEnabled
    />
  )
}

afterEach(() => {
  topup.realCard = false
  flow.operationError = undefined
  vi.restoreAllMocks()
})

const site = vi.hoisted(() => ({ tenant_id: 0 }))
const flow = vi.hoisted(() => ({
  wallet: undefined as import('./payment-flow-types').WalletState | undefined,
  create: vi.fn(),
  operationError: undefined as unknown,
}))
const topup = vi.hoisted(() => ({
  info: null as import('./types').TopupInfo | null,
  realCard: false,
}))
vi.mock('./hooks/use-wallet-payment-flow', () => ({
  useWalletPaymentIdentity: () => ['test', 0, 11, 'session'],
  useWalletPaymentFlow: () => ({
    wallet: flow.wallet,
    loading: false,
    error: false,
    creating: false,
    busy: false,
    writesReady: true,
    notice: '',
    operationError: flow.operationError,
    apply: vi.fn(),
    restore: vi.fn(),
    refresh: vi.fn(),
    act: vi.fn(),
    resume: vi.fn(),
    acknowledge: vi.fn(),
    create: flow.create,
  }),
}))
vi.mock('./payment-flow-api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./payment-flow-api')>()),
  quoteWalletPayment: vi.fn(),
}))
vi.mock('@/features/site-config', () => ({
  useSiteConfig: () => ({ data: site }),
}))
vi.mock('@/features/membership/components/wallet-summary', () => ({
  MembershipWalletSummary: () => <p>Membership benefits</p>,
}))
vi.mock('./components/subscription-plans-card', () => ({
  SubscriptionPlansCard: () => <p>Subscription benefits</p>,
}))
vi.mock('./components/recharge-form-card', async (importOriginal) => {
  const { RechargeFormCard } =
    await importOriginal<typeof import('./components/recharge-form-card')>()
  return {
    RechargeFormCard: (props: React.ComponentProps<typeof RechargeFormCard>) =>
      topup.realCard ? (
        <RechargeFormCard {...props} />
      ) : (
        <>
          <p>Customer topup</p>
          {props.membership}
          {props.topupInfo && (
            <>
              <input
                aria-label='Top-up amount'
                value={props.topupAmount}
                onChange={(event) =>
                  props.onTopupAmountChange(Number(event.target.value))
                }
              />
              {props.quote && <p>{props.quote.quote_token}</p>}
              <button
                type='button'
                disabled={!props.paymentQuoteValid || props.calculating}
                onClick={props.onPaymentSubmit}
              >
                Review and Pay
              </button>
              {props.creemProducts?.map((product) => (
                <button
                  key={product.productId}
                  type='button'
                  onClick={() => props.onCreemProductSelect?.(product)}
                >
                  {product.name}
                </button>
              ))}
            </>
          )}
        </>
      ),
  }
})
vi.mock('./components/dialogs/billing-history-dialog', () => ({
  BillingHistoryDialog: (props: { open: boolean; unfinished?: boolean }) =>
    props.open ? (
      <p>{props.unfinished ? 'Unfinished history' : 'Wallet history'}</p>
    ) : null,
}))
vi.mock('./components/dialogs/creem-confirm-dialog', () => ({
  CreemConfirmDialog: () => null,
}))
vi.mock('./components/dialogs/payment-confirm-dialog', () => ({
  PaymentConfirmDialog: () => null,
}))
vi.mock('./hooks', () => ({
  usePayment: () => ({
    processing: false,
    calculatePaymentAmount: vi.fn(),
    processPayment: vi.fn(),
  }),
  useRedemption: () => ({ redeeming: false, redeemCode: vi.fn() }),
  useCreemPayment: () => ({ processing: false, processCreemPayment: vi.fn() }),
  useWaffoPayment: () => ({ processing: false, processWaffoPayment: vi.fn() }),
  useWaffoPancakePayment: () => ({
    processing: false,
    processWaffoPancakePayment: vi.fn(),
  }),
}))

it('reviews exact campaign credits and returns to whole-credit pricing on pause', async () => {
  topup.realCard = true
  site.tenant_id = 0
  flow.wallet = paymentWallet()
  flow.create.mockReset()
  const signed = campaignQuote()
  const quote = vi
    .mocked(quoteWalletPayment)
    .mockReset()
    .mockImplementation(async (request) =>
      request.paid_minor ? signed : paymentQuote(alipayBonusPricing())
    )
  const info: TopupInfo = {
    enable_online_topup: true,
    enable_stripe_topup: false,
    pay_methods: [{ name: 'Alipay', type: 'alipay' }],
    min_topup: 10,
    stripe_min_topup: 1,
    amount_options: [100],
    discount: { 100: 0.98 },
    topup_campaign: {
      status: 'active',
      name: 'New Year',
      version: 'v1',
      methods: ['alipay'],
      rate_bps: 8500,
      min_minor: 100,
      max_minor: 99999999,
      regular_unit: '1',
      unit_price: '0.85',
      starts_at: 1_789_999_999,
      ends_at: 1_790_001_000,
      server_time: signed.server_time,
      presets: [
        { paid_minor: 100, credit: { amount: '1.17647', unit: 'USD' } },
      ],
    },
  }
  const client = new QueryClient()
  const wallet = (data: TopupInfo) => (
    <QueryClientProvider client={client}>
      <Wallet
        topupInfo={data}
        presetAmounts={[{ value: 100 }]}
        topupLoading={false}
      />
    </QueryClientProvider>
  )
  const { rerender } = render(wallet(info))
  const summary = await screen.findByRole('complementary', {
    name: 'Payment details',
  })
  const button = within(summary).getByRole('button')
  await waitFor(() => expect(button).toBeEnabled())
  expect(quote).toHaveBeenCalledExactlyOnceWith(
    {
      payment_provider: 'epay',
      payment_method: 'alipay',
      paid_minor: '100',
      campaign_version: 'v1',
    },
    expect.any(AbortSignal)
  )
  fireEvent.click(button)
  const dialog = await screen.findByRole('dialog')
  expect(within(dialog).getByText('1.17647 USD')).toBeVisible()
  expect(flow.create).not.toHaveBeenCalled()
  fireEvent.click(within(dialog).getByRole('button', { name: /Pay / }))
  expect(flow.create).toHaveBeenCalledExactlyOnceWith(signed)
  const input = screen.getByRole('textbox', { name: 'Custom payment in CNY' })
  for (const value of ['0.99', '1.234', '1000000.01']) {
    fireEvent.change(input, { target: { value } })
    expect(button).toBeDisabled()
  }
  fireEvent.change(input, { target: { value: '00000001.99' } })
  await waitFor(() =>
    expect(quote).toHaveBeenLastCalledWith(
      expect.objectContaining({ paid_minor: '199' }),
      expect.any(AbortSignal)
    )
  )
  rerender(
    wallet({
      ...info,
      topup_campaign: undefined,
      alipay_topup_bonus: { status: 'active', tiers_bps: { '100': 200 } },
    })
  )
  expect(await screen.findByText('102 USD')).toBeVisible()
  expect(quote).toHaveBeenLastCalledWith(
    {
      payment_provider: 'epay',
      payment_method: 'alipay',
      amount: '100',
      promotion_capability: 1,
    },
    expect.any(AbortSignal)
  )
})
it('uses the signed Alipay quote for the selected tier and the same custom amount', async () => {
  topup.realCard = true
  site.tenant_id = 0
  flow.wallet = paymentWallet()
  flow.create.mockReset()
  const price = alipayBonusPricing()
  const quoted = paymentQuote(price)
  const quoteMock = vi.mocked(quoteWalletPayment)
  quoteMock.mockReset().mockImplementation(async (request) =>
    request.amount === '100'
      ? quoted
      : paymentQuote({
          promotion: {
            ...price.promotion,
            bonus_bps: 0,
            bonus_quota: '0',
            bonus_credit_display: { amount: '0', unit: 'USD' },
          },
          quote_token: `QUOTE-${request.amount}`,
        })
  )
  const info: TopupInfo = {
    enable_online_topup: true,
    enable_stripe_topup: false,
    pay_methods: [{ name: 'Alipay', type: 'alipay' }],
    min_topup: 1,
    stripe_min_topup: 1,
    amount_options: [100],
    discount: { 100: 0.98 },
    alipay_topup_bonus: { status: 'active', tiers_bps: { '100': 200 } },
  }
  const client = new QueryClient()
  render(
    <QueryClientProvider client={client}>
      <Wallet
        topupInfo={info}
        presetAmounts={[{ value: 100 }]}
        topupLoading={false}
      />
    </QueryClientProvider>
  )
  expect(await screen.findByText('102 USD')).toBeVisible()
  const summary = screen.getByRole('complementary', { name: 'Payment Summary' })
  expect(within(summary).getByText('+2')).toBeVisible()
  expect(quoteMock).toHaveBeenLastCalledWith(
    {
      payment_provider: 'epay',
      payment_method: 'alipay',
      amount: '100',
      promotion_capability: 1,
    },
    expect.any(AbortSignal)
  )
  fireEvent.click(screen.getByRole('button', { name: 'Review and Pay' }))
  expect(flow.create).toHaveBeenCalledExactlyOnceWith(quoted)
  flow.create.mockClear()
  fireEvent.click(screen.getByRole('button', { name: /Custom Amount/ }))
  const input = screen.getByRole('spinbutton', { name: 'Custom Amount' })
  fireEvent.change(input, { target: { value: '99' } })
  expect(screen.getByRole('button', { name: 'Review and Pay' })).toBeDisabled()
  await waitFor(() =>
    expect(quoteMock).toHaveBeenLastCalledWith(
      expect.objectContaining({ amount: '99' }),
      expect.any(AbortSignal)
    )
  )
  fireEvent.change(input, { target: { value: '100' } })
  expect(await screen.findByText('102 USD')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Review and Pay' }))
  expect(flow.create).toHaveBeenCalledExactlyOnceWith(quoted)
  client.clear()
})

it('uses threshold quotes and blocks stale exact pricing during rollout', async () => {
  site.tenant_id = 0
  flow.wallet = paymentWallet()
  flow.create.mockReset()
  const exactPromotion = {
    mode: 'bonus' as const,
    bonus_bps: 0,
    base_quota: '450000000',
    bonus_quota: '0',
    base_credit_display: { amount: '900', unit: 'USD' },
    bonus_credit_display: { amount: '0', unit: 'USD' },
  }
  const cash = { amount_minor: '90000', currency: 'CNY', exponent: 2 }
  const exactQuote = paymentQuote({
    quote_token: 'EXACT-900',
    expected_payment: cash,
    payable_payment: cash,
    credited_quota: '450000000',
    credit_display: { amount: '900', unit: 'USD' },
    promotion: exactPromotion,
  })
  const thresholdQuote = paymentQuote({
    ...exactQuote,
    quote_token: 'THRESHOLD-900',
    credited_quota: '486000000',
    credit_display: { amount: '972', unit: 'USD' },
    promotion: {
      ...exactPromotion,
      bonus_bps: 800,
      bonus_quota: '36000000',
      bonus_credit_display: { amount: '72', unit: 'USD' },
    },
  })
  const quoteMock = vi.mocked(quoteWalletPayment)
  quoteMock.mockReset().mockResolvedValue(exactQuote)
  const refresh = vi.fn(async () => undefined)
  const client = new QueryClient()
  render(
    <QueryClientProvider client={client}>
      <Wallet
        topupInfo={{
          enable_online_topup: true,
          enable_stripe_topup: false,
          pay_methods: [{ name: 'Alipay', type: 'alipay' }],
          min_topup: 1,
          stripe_min_topup: 1,
          amount_options: [],
          discount: {},
          alipay_topup_bonus: {
            status: 'active',
            tier_selection: 'threshold',
            tiers_bps: { 800: 800, 1000: 1000 },
          },
        }}
        presetAmounts={[]}
        topupLoading={false}
        onRefreshTopupInfo={refresh}
      />
    </QueryClientProvider>
  )
  fireEvent.change(screen.getByRole('textbox', { name: 'Top-up amount' }), {
    target: { value: '900' },
  })
  await waitFor(() =>
    expect(quoteMock).toHaveBeenLastCalledWith(
      {
        payment_provider: 'epay',
        payment_method: 'alipay',
        amount: '900',
        promotion_capability: 1,
        tier_selection: 'threshold',
      },
      expect.any(AbortSignal)
    )
  )
  await waitFor(() => expect(refresh).toHaveBeenCalled())
  const pay = screen.getByRole('button', { name: 'Review and Pay' })
  expect(pay).toBeDisabled()
  expect(screen.queryByText('EXACT-900')).not.toBeInTheDocument()
  fireEvent.click(pay)
  expect(flow.create).not.toHaveBeenCalled()

  quoteMock.mockResolvedValue(thresholdQuote)
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(await screen.findByText('THRESHOLD-900')).toBeVisible()
  fireEvent.click(pay)
  expect(flow.create).toHaveBeenCalledExactlyOnceWith(thresholdQuote)
  client.clear()
})

it('refreshes a rejected unexpired quote and waits for a new pay click', async () => {
  site.tenant_id = 0
  flow.wallet = paymentWallet()
  flow.create.mockReset()
  const price = alipayBonusPricing()
  const original = paymentQuote({ ...price, quote_token: 'ORIGINAL-QUOTE' })
  const fresh = paymentQuote({ ...price, quote_token: 'UPDATED-QUOTE' })
  const refreshInfo = vi.fn().mockResolvedValue(undefined)
  vi.mocked(quoteWalletPayment)
    .mockReset()
    .mockResolvedValueOnce(original)
    .mockResolvedValueOnce(fresh)
  const info: TopupInfo = {
    enable_online_topup: true,
    enable_stripe_topup: false,
    pay_methods: [{ name: 'Alipay', type: 'alipay' }],
    min_topup: 1,
    stripe_min_topup: 1,
    amount_options: [100],
    discount: {},
    alipay_topup_bonus: { status: 'active', tiers_bps: { '100': 200 } },
  }
  const client = new QueryClient()
  const page = (
    <QueryClientProvider client={client}>
      <Wallet
        topupInfo={info}
        presetAmounts={[{ value: 100 }]}
        topupLoading={false}
        onRefreshTopupInfo={refreshInfo}
      />
    </QueryClientProvider>
  )
  const mounted = render(page)
  await screen.findByText('ORIGINAL-QUOTE')
  fireEvent.click(screen.getByRole('button', { name: 'Review and Pay' }))
  expect(flow.create).toHaveBeenCalledExactlyOnceWith(original)
  flow.operationError = new WalletPaymentError('QUOTE_STALE', undefined, {
    status: 409,
  })
  mounted.rerender(
    <QueryClientProvider client={client}>
      <Wallet
        topupInfo={info}
        presetAmounts={[{ value: 100 }]}
        topupLoading={false}
        onRefreshTopupInfo={refreshInfo}
      />
    </QueryClientProvider>
  )
  expect(await screen.findByText('UPDATED-QUOTE')).toBeVisible()
  expect(
    screen.getByText(
      'The payment quote has changed. Review the updated amounts before paying.'
    )
  ).toBeVisible()
  expect(refreshInfo).toHaveBeenCalledOnce()
  expect(flow.create).toHaveBeenCalledTimes(1)
  fireEvent.click(screen.getByRole('button', { name: 'Review and Pay' }))
  expect(flow.create).toHaveBeenLastCalledWith(fresh)
  client.clear()
})

it('refreshes the Alipay directory after an unavailable quote and waits for manual retry', async () => {
  topup.realCard = true
  site.tenant_id = 0
  flow.wallet = paymentWallet()
  flow.create.mockReset()
  const refreshInfo = vi.fn().mockResolvedValue(undefined)
  const quoteMock = vi.mocked(quoteWalletPayment)
  quoteMock
    .mockReset()
    .mockRejectedValueOnce(
      new WalletPaymentError('WALLET_STATE_UNAVAILABLE', undefined, {
        status: 503,
      })
    )
    .mockResolvedValueOnce(paymentQuote(alipayBonusPricing()))
  const client = new QueryClient()
  render(
    <QueryClientProvider client={client}>
      <Wallet
        topupInfo={{
          enable_online_topup: true,
          enable_stripe_topup: false,
          pay_methods: [{ name: 'Alipay', type: 'alipay' }],
          min_topup: 1,
          stripe_min_topup: 1,
          amount_options: [100],
          discount: {},
          alipay_topup_bonus: { status: 'active', tiers_bps: { '100': 200 } },
        }}
        presetAmounts={[{ value: 100 }]}
        topupLoading={false}
        onRefreshTopupInfo={refreshInfo}
      />
    </QueryClientProvider>
  )
  expect(
    await screen.findByText(
      'Alipay recharge is temporarily unavailable. Refresh to try again.'
    )
  ).toBeVisible()
  expect(refreshInfo).toHaveBeenCalledOnce()
  expect(quoteMock).toHaveBeenCalledOnce()
  expect(screen.getByRole('button', { name: 'Review and Pay' })).toBeDisabled()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('102 USD')).toBeVisible()
  expect(refreshInfo).toHaveBeenCalledTimes(2)
  expect(quoteMock).toHaveBeenCalledTimes(2)
  expect(flow.create).not.toHaveBeenCalled()
  client.clear()
})

it.each([0, 12])(
  'Host tenant %s offers topup and only platform Hosts mount subscription modules',
  async (tenantId) => {
    site.tenant_id = tenantId
    flow.wallet = paymentWallet()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <Wallet
          topupInfo={topup.info}
          presetAmounts={[]}
          topupLoading={false}
        />
      </QueryClientProvider>
    )
    expect(await screen.findByText('Customer topup')).toBeVisible()
    for (const label of ['Membership benefits', 'Subscription benefits']) {
      if (tenantId === 0) expect(screen.getByText(label)).toBeVisible()
      else expect(screen.queryByText(label)).not.toBeInTheDocument()
    }
  }
)

it('hides purchase modules during a current order while its details remain visible', () => {
  const order = paymentOrder({ allowed_actions: ['reconcile'] })
  flow.wallet = paymentWallet(order)
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Wallet topupInfo={topup.info} presetAmounts={[]} topupLoading={false} />
    </QueryClientProvider>
  )
  expect(screen.queryByText('Customer topup')).not.toBeInTheDocument()
  expect(screen.queryByText('Subscription benefits')).not.toBeInTheDocument()
  expect(screen.queryByText('Membership benefits')).not.toBeInTheDocument()
  expect(
    screen.getByRole('heading', { name: 'Awaiting payment' })
  ).toBeVisible()
})
it('keeps independent idle capabilities visible when online purchase is disabled', () => {
  site.tenant_id = 0
  flow.wallet = paymentWallet(null, {
    can_create: false,
    create_block_reason_code: 'PAYMENT_DISABLED',
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Wallet topupInfo={topup.info} presetAmounts={[]} topupLoading={false} />
    </QueryClientProvider>
  )
  expect(screen.getByText('Customer topup')).toBeVisible()
  expect(screen.getByText('Subscription benefits')).toBeVisible()
  expect(screen.getByText('Online top-up is currently disabled.')).toBeVisible()
})
it('opens the other-unfinished entry separately from the normal wallet history', () => {
  flow.wallet = paymentWallet(paymentOrder(), { other_unfinished_count: 2 })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <Wallet topupInfo={topup.info} presetAmounts={[]} topupLoading={false} />
    </QueryClientProvider>
  )
  fireEvent.click(
    screen.getByRole('button', { name: 'View other unfinished orders (2)' })
  )
  expect(screen.getByText('Unfinished history')).toBeVisible()
  fireEvent.click(
    screen.getAllByRole('button', { name: 'Order History' })[0] as HTMLElement
  )
  expect(screen.getByText('Wallet history')).toBeVisible()
})
it('debounces quote inputs and hides a previous amount until the final amount is quoted', async () => {
  vi.useFakeTimers()
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const quoteMock = vi.mocked(quoteWalletPayment)
  quoteMock.mockReset().mockImplementation(async (request) => ({
    ...paymentQuote(),
    quote_token: `QUOTE-${request.amount}`,
  }))
  flow.create.mockReset()
  flow.wallet = paymentWallet()
  topup.info = {
    enable_online_topup: false,
    enable_stripe_topup: true,
    pay_methods: [],
    min_topup: 10,
    stripe_min_topup: 10,
    amount_options: [],
    discount: {},
  }
  const mounted = render(
    <QueryClientProvider client={client}>
      <Wallet topupInfo={topup.info} presetAmounts={[]} topupLoading={false} />
    </QueryClientProvider>
  )
  try {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(301)
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(quoteMock).toHaveBeenCalledTimes(1)
    expect(screen.getByText('QUOTE-10')).toBeVisible()
    fireEvent.change(screen.getByLabelText('Top-up amount'), {
      target: { value: '20' },
    })
    fireEvent.change(screen.getByLabelText('Top-up amount'), {
      target: { value: '200' },
    })
    expect(screen.queryByText('QUOTE-10')).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Review and Pay' })
    ).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Review and Pay' }))
    expect(flow.create).not.toHaveBeenCalled()
    expect(quoteMock).toHaveBeenCalledTimes(1)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(301)
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(quoteMock).toHaveBeenCalledTimes(2)
    expect(quoteMock).toHaveBeenLastCalledWith(
      expect.objectContaining({ amount: '200' }),
      expect.any(AbortSignal)
    )
    expect(screen.getByText('QUOTE-200')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Review and Pay' })).toBeEnabled()
    fireEvent.click(screen.getByRole('button', { name: 'Review and Pay' }))
    expect(flow.create).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ quote_token: 'QUOTE-200' })
    )
    expect(
      screen.queryByRole('heading', { name: 'Confirm top-up order' })
    ).not.toBeInTheDocument()
  } finally {
    mounted.unmount()
    client.clear()
    topup.info = null
    vi.useRealTimers()
  }
})

it.each(['epay', 'creem'])(
  '%s refreshes an expired quote without creating, then submits with one click',
  async (provider) => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const quoteMock = vi.mocked(quoteWalletPayment)
    quoteMock.mockReset().mockImplementation(async (request) => ({
      ...paymentQuote(),
      payment_provider: request.payment_provider,
      payment_method: request.payment_method,
      quote_token: `EXPIRED-${request.payment_provider}`,
      expires_at: 1,
    }))
    flow.create.mockReset()
    flow.wallet = paymentWallet()
    topup.info = {
      enable_online_topup: provider === 'epay',
      enable_stripe_topup: false,
      enable_creem_topup: provider === 'creem',
      pay_methods:
        provider === 'epay' ? [{ name: 'Alipay', type: 'alipay' }] : [],
      min_topup: 10,
      stripe_min_topup: 10,
      amount_options: [],
      discount: {},
      creem_products: [
        {
          name: 'Creem top-up',
          productId: 'product-1',
          price: 10,
          quota: 10,
          currency: 'USD',
        },
      ],
    }
    const mounted = render(
      <QueryClientProvider client={client}>
        <Wallet
          topupInfo={topup.info}
          presetAmounts={[]}
          topupLoading={false}
        />
      </QueryClientProvider>
    )
    try {
      if (provider === 'creem') {
        fireEvent.click(screen.getByRole('button', { name: 'Creem top-up' }))
      }
      await screen.findByText(
        provider === 'creem' ? '10 USD' : `EXPIRED-${provider}`
      )
      expect(flow.create).not.toHaveBeenCalled()
      const freshQuote = {
        ...paymentQuote(),
        payment_provider: provider,
        payment_method: provider === 'epay' ? 'alipay' : 'creem',
        quote_token: `FRESH-${provider}`,
        credit_display: { amount: '20', unit: 'USD' },
      }
      quoteMock.mockResolvedValue(freshQuote)
      const paymentButtons = () =>
        screen.getAllByRole('button', { name: 'Review and Pay' })
      fireEvent.click(paymentButtons()[paymentButtons().length - 1])
      expect(flow.create).not.toHaveBeenCalled()
      await screen.findByText(
        provider === 'creem' ? '20 USD' : `FRESH-${provider}`
      )
      fireEvent.click(paymentButtons()[paymentButtons().length - 1])
      expect(flow.create).toHaveBeenCalledExactlyOnceWith(freshQuote)
      expect(
        screen.queryByRole('heading', { name: 'Confirm top-up order' })
      ).not.toBeInTheDocument()
    } finally {
      mounted.unmount()
      client.clear()
      topup.info = null
    }
  }
)

it('refreshes unchanged expired payment terms and continues from the same click', async () => {
  vi.spyOn(window, 'open').mockReturnValue(null)
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const quoteMock = vi.mocked(quoteWalletPayment)
  const old = { ...paymentQuote(), expires_at: 1, quote_token: 'EXPIRED' }
  const fresh = { ...paymentQuote(), quote_token: 'FRESH' }
  quoteMock.mockReset().mockResolvedValueOnce(old).mockResolvedValueOnce(fresh)
  flow.create.mockReset()
  flow.wallet = paymentWallet()
  topup.info = {
    enable_online_topup: true,
    enable_stripe_topup: false,
    pay_methods: [{ name: 'Alipay', type: 'alipay' }],
    min_topup: 10,
    stripe_min_topup: 10,
    amount_options: [],
    discount: {},
  }
  const mounted = render(
    <QueryClientProvider client={client}>
      <Wallet topupInfo={topup.info} presetAmounts={[]} topupLoading={false} />
    </QueryClientProvider>
  )
  try {
    await screen.findByText('EXPIRED')
    fireEvent.click(screen.getByRole('button', { name: 'Review and Pay' }))
    await waitFor(() =>
      expect(flow.create).toHaveBeenCalledExactlyOnceWith(
        fresh,
        expect.objectContaining({ navigated: false })
      )
    )
    expect(quoteMock).toHaveBeenCalledTimes(2)
  } finally {
    mounted.unmount()
    client.clear()
    topup.info = null
  }
})
it('reuses an unexpired quote when switching amount A to B and back to A', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const quoteMock = vi.mocked(quoteWalletPayment)
  quoteMock.mockReset().mockImplementation(async (request) => ({
    ...paymentQuote(),
    quote_token: `CACHED-${request.amount}`,
  }))
  flow.wallet = paymentWallet()
  topup.info = {
    enable_online_topup: true,
    enable_stripe_topup: false,
    pay_methods: [{ name: 'Alipay', type: 'alipay' }],
    min_topup: 10,
    stripe_min_topup: 10,
    amount_options: [],
    discount: {},
  }
  const mounted = render(
    <QueryClientProvider client={client}>
      <Wallet topupInfo={topup.info} presetAmounts={[]} topupLoading={false} />
    </QueryClientProvider>
  )
  try {
    await screen.findByText('CACHED-10')
    fireEvent.change(screen.getByLabelText('Top-up amount'), {
      target: { value: '20' },
    })
    await screen.findByText('CACHED-20')
    fireEvent.change(screen.getByLabelText('Top-up amount'), {
      target: { value: '10' },
    })
    await screen.findByText('CACHED-10')
    expect(quoteMock).toHaveBeenCalledTimes(2)
  } finally {
    mounted.unmount()
    client.clear()
    topup.info = null
  }
})

it('shows a local quote failure while offline instead of leaving the quote paused indefinitely', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const quoteMock = vi.mocked(quoteWalletPayment)
  quoteMock.mockReset().mockRejectedValue(new Error('offline'))
  flow.wallet = paymentWallet()
  const info: TopupInfo = {
    enable_online_topup: true,
    enable_stripe_topup: false,
    pay_methods: [{ name: 'Alipay', type: 'alipay' }],
    min_topup: 10,
    stripe_min_topup: 10,
    amount_options: [10],
    discount: {},
  }
  onlineManager.setOnline(false)
  const mounted = render(
    <QueryClientProvider client={client}>
      <Wallet
        topupInfo={info}
        presetAmounts={[{ value: 10 }]}
        topupLoading={false}
      />
    </QueryClientProvider>
  )
  try {
    expect(
      await screen.findByText(
        'We could not obtain a valid payment quote. Please try again.'
      )
    ).toBeVisible()
    expect(quoteMock).toHaveBeenCalledTimes(1)
    expect(
      screen.getByRole('button', { name: 'Review and Pay' })
    ).toBeDisabled()
  } finally {
    mounted.unmount()
    client.clear()
    onlineManager.setOnline(true)
  }
})

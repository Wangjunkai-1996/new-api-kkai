import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import * as clipboard from '@/lib/copy-to-clipboard'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { User } from '../../types'
import { RefundCommandForm } from '../refund-command-form'
import { RefundDialog } from '../refund-dialog'

const verify = vi.hoisted(() => vi.fn())
const capabilities = vi.hoisted(() => ({ newRefundEnabled: true }))
vi.mock('../users-provider', () => ({
  useUsers: () => ({
    newRefundEnabled: capabilities.newRefundEnabled,
    requestVerification: verify,
    verificationActive: false,
    setOpen: vi.fn(),
    triggerRefresh: vi.fn(),
  }),
}))
const ok = (data: unknown) => ({ data: { success: true, data } })
const user = { id: 2, tenant_id: 0, username: 'wallet-test', role: 1 } as User
const money = (amount_minor: string) => ({
  amount_minor,
  currency: 'CNY',
  exponent: 2,
})
function setup(
  confirmable = true,
  canSettle = true,
  items?: unknown[],
  quoteFields?: Record<string, unknown>,
  detailFields?: Record<string, unknown>
) {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'operator',
    role: canSettle ? 100 : 10,
    permissions: { admin_permissions: { wallet_refund: { read: true } } },
  })
  const detail = {
    refund_id: 'r-1234',
    state: 'processing',
    version: 2,
    clear_quota: '600',
    cleared_at: 2,
    created_at: 1,
    reason: '客服处理',
    user_id: 2,
    items: items ?? [],
    cash_totals: [money('50000')],
    paid_totals: [],
    allowed_actions: [],
    ...detailFields,
  }
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/user/2/refunds/r-1234') return ok(detail)
    return ok(
      items ||
        (config?.params as { operation_key?: string } | undefined)
          ?.operation_key
        ? { items: [detail], total: 1 }
        : { items: [], total: 0 }
    )
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url.endsWith('/quote')) {
      return ok({
        quote_token: 'tk',
        quote_digest: 'digest',
        expires_at: Math.floor(Date.now() / 1000) + 100,
        clear_quota: confirmable ? '600' : '50',
        cash_totals: [money(confirmable ? '50000' : '0')],
        confirmable,
        items: [],
        blockers: canSettle
          ? []
          : [
              { code: 'FUNDING_HISTORY_UNVERIFIED' },
              { code: 'UNKNOWN_PAYMENT', top_up_id: 12 },
            ],
        rebate_summary: {
          eligible_quota: '50',
          held_quota: '20',
          waived_quota: '30',
        },
        ...quoteFields,
      })
    }
    throw new Error('Network error')
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <RefundDialog user={user} />
    </QueryClientProvider>
  )
  return { get, post }
}
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  verify.mockReset()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: DEFAULT_CURRENCY_CONFIG })
  capabilities.newRefundEnabled = true
  useAuthStore.getState().auth.setUser(null)
})

it('keeps refund history and the assigned operator settlement controls when new refunds are paused', async () => {
  capabilities.newRefundEnabled = false
  const { post } = setup(
    true,
    true,
    [1, 3].map((operatorId) => ({
      item_id: `item-${operatorId}`,
      source_kind: 'topup',
      state: 'claimed',
      clear_quota: '300',
      version: 2,
      claimed_by: operatorId,
      allowed_actions: ['claim', 'receipt', 'cancel'],
    }))
  )

  await userEvent.click(await screen.findByRole('button', { name: /r-1234/ }))
  expect(
    await screen.findByRole('button', { name: 'Verify receipt' })
  ).toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Cancel unpaid item' })
  ).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Refund quote' })).toBeNull()
  expect(post).not.toHaveBeenCalled()
})

it('keeps zero cash wallets intact and disables confirmation', async () => {
  setup(false, true, undefined, {
    wallet_balance_quota: '25000000',
    clear_quota: '0',
    items: [
      {
        source_kind: 'topup',
        trade_no: 'used-at-original-rate',
        clear_quota: '25000000',
        consumed_quota: '475000000',
        price_numerator: '1',
        price_denominator: '5000',
        paid: money('90000'),
        occupied: money('0'),
        refund: money('0'),
      },
    ],
  })
  await screen.findByText('No refundable cash')
  expect(screen.getByText('Cash refund').parentElement).toHaveTextContent(
    'CNY 0.00'
  )
  await userEvent.click(screen.getByText(/used-at-original-rate/))
  expect(
    screen.getByText(/Original payment received · CNY 900.00/)
  ).toBeVisible()
  expect(screen.getByText('CNY 950.00')).toBeVisible()
  expect(screen.getByText('CNY 1.00 per $1 in wallet credit')).toBeVisible()
  expect(
    screen.getByText(
      'Usage priced at the original rate has used up this payment.'
    )
  ).toBeVisible()
  expect(screen.getByText('Wallet credit balance · $50')).toBeVisible()
  await userEvent.type(screen.getByLabelText('Refund reason'), '客服处理')
  expect(
    screen.getByRole('button', { name: 'Confirm wallet refund' })
  ).toBeDisabled()
  expect(verify).not.toHaveBeenCalled()
})

it('shows the evidence blockers without settlement controls for a read-only admin', async () => {
  setup(false, false)
  await screen.findByText(/how the remaining balance is split between top-ups/)
  expect(screen.getByText(/Unverified payment/)).toBeVisible()
  expect(screen.getByText('Wallet credit balance · $0.0001')).toBeVisible()
  expect(screen.getByText('Wallet credits to freeze · $0')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Submit evidence' })
  ).not.toBeInTheDocument()
})
it('shows verified historical deposits separately from the refundable balance and identifies missing evidence per order', async () => {
  setup(false, true, undefined, {
    wallet_balance_quota: '-3',
    clear_quota: '0',
    cash_totals: [],
    historical_orders: [
      {
        top_up_id: 1,
        trade_no: 'reconciled-1',
        paid: money('90000'),
        credited_quota: '9007199254740993',
        blockers: ['MISSING_BASE_PRICE'],
      },
      {
        top_up_id: 2,
        trade_no: 'pending-2',
        paid: null,
        credited_quota: null,
        blockers: ['UNKNOWN_PAYMENT'],
      },
    ],
    blockers: [
      { code: 'FUNDING_HISTORY_UNVERIFIED' },
      { code: 'MISSING_BASE_PRICE', top_up_id: 1, trade_no: 'reconciled-1' },
      { code: 'UNKNOWN_PAYMENT', top_up_id: 2, trade_no: 'pending-2' },
    ],
  })
  await screen.findByRole('heading', {
    name: 'Historical top-up reconciliation',
  })
  const rows = screen.getAllByRole('listitem')
  expect(rows).toHaveLength(2)
  expect(within(rows[0]).getByText('CNY 900.00')).toBeVisible()
  expect(within(rows[0]).getByText('$18,014,398,509.481986')).toBeVisible()
  expect(screen.getAllByText('Missing original price')).toHaveLength(1)
  expect(within(rows[1]).getAllByText('Unverified')).toHaveLength(2)
  expect(
    within(rows[1]).getByRole('button', { name: 'Match original payment' })
  ).toBeVisible()
  expect(
    screen.queryByText(
      'Usage priced at the original rate has used up this payment.'
    )
  ).toBeNull()
  expect(screen.getByText('Wallet credit balance · -$0.000006')).toBeVisible()
  expect(screen.getByText('Wallet credits to freeze · $0')).toBeVisible()
  expect(screen.getByText('Cash refund').parentElement).toHaveTextContent(
    'Cash refund · The wallet records do not establish how the remaining balance is split between top-ups.'
  )
  await userEvent.type(
    screen.getByLabelText('Refund reason'),
    'review requested'
  )
  expect(
    screen.getByRole('button', { name: 'Confirm wallet refund' })
  ).toBeDisabled()
  expect(verify).not.toHaveBeenCalled()
})
it('explains unreconciled hourly usage beside the refund amount and keeps separate order blockers visible', async () => {
  setup(false, true, undefined, {
    wallet_balance_quota: '5000000',
    clear_quota: '0',
    cash_totals: [],
    historical_orders: [
      {
        top_up_id: 12,
        trade_no: 'legacy-12',
        paid: money('1000'),
        credited_quota: '5000000',
        blockers: ['MISSING_BASE_PRICE'],
      },
    ],
    blockers: [
      { code: 'LEGACY_USAGE_UNVERIFIED' },
      { code: 'MISSING_BASE_PRICE', top_up_id: 12 },
    ],
  })
  const label = await screen.findByText('Cash refund')
  expect(label.parentElement).toHaveTextContent(
    'The hourly usage totals do not confirm how much was charged to this wallet.'
  )
  expect(screen.getAllByText(/hourly usage totals/)).toHaveLength(1)
  expect(screen.getByText('Missing original price')).toBeVisible()
  expect(screen.getByText('Wallet credit balance · $10')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Copy refund explanation' })
  ).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Confirm wallet refund' })
  ).toBeDisabled()
})
it('confirms redeemed wallet credit at online rates without an original payment', async () => {
  setup(true, true, undefined, {
    wallet_balance_quota: '4656100',
    redemption_estimate_totals: [money('931')],
    cash_totals: [money('931')],
    clear_quota: '4656100',
    blockers: [],
    items: [
      {
        redemption_id: 765,
        redemption_estimate: {
          online_price: money('1000'),
          regular_usage: money('69'),
          refund: money('931'),
        },
        source_kind: 'redemption',
        credited_quota: '5000000',
        clear_quota: '4656100',
        consumed_quota: '343900',
      },
    ],
  })
  const summary = await screen.findByText(
    /Credit from a redemption code · #765/
  )
  expect(summary).toBeVisible()
  expect(summary).toHaveTextContent('Cash refund · CNY 9.31')
  expect(summary).toHaveTextContent(
    'Price for the same online top-up · CNY 10.00 · Usage at the regular price · CNY 0.69'
  )
  expect(summary).not.toHaveTextContent('Original payment received')
  expect(summary).toHaveTextContent(
    'Credits added · $10 · Used wallet credit · $0.6878'
  )
  expect(screen.getByText('Wallet credit balance · $9.31')).toBeVisible()
  expect(
    screen.getByText(/Confirmation freezes the displayed wallet credits/)
  ).toBeVisible()
  expect(screen.queryByText(/do not link this balance/)).not.toBeInTheDocument()
  expect(screen.queryByText('No refundable cash')).not.toBeInTheDocument()
  expect(
    screen.getByText('Cash refund', { selector: 'strong' }).parentElement
  ).toHaveTextContent('CNY 9.31')
  await userEvent.type(screen.getByLabelText('Refund reason'), 'request')
  expect(
    screen.getByRole('button', { name: 'Confirm wallet refund' })
  ).toBeEnabled()
  expect(document.body).not.toHaveTextContent(
    /4656100|343900|5000000|Quota units|Tokens/
  )
  await userEvent.click(summary)
  expect(screen.getByText('$9.3122')).toBeVisible()
  expect(screen.queryByText('Transaction ID')).not.toBeInTheDocument()
  expect(screen.queryByText('Merchant account')).not.toBeInTheDocument()
})

it('explains legacy unpriced redemptions without asking for the purchase order', async () => {
  setup(false, true, undefined, {
    blockers: [
      { code: 'FUNDING_EVIDENCE_MISSING' },
      { code: 'BILLING_IN_FLIGHT' },
    ],
    items: [{ source_kind: 'unknown', redemption_id: 7, clear_quota: '10' }],
    cash_totals: [],
  })
  expect(
    await screen.findByText(
      'A refund price is not yet available for this redemption.'
    )
  ).toBeVisible()
  expect(screen.getByText('Unsettled usage')).toBeVisible()
  expect(screen.queryByText(/purchase order/i)).toBeNull()
  expect(
    screen.getByRole('button', { name: 'Confirm wallet refund' })
  ).toBeDisabled()
})

it('records an offline transfer against the redemption from refund history', async () => {
  const { post } = setup(true, true, [
    {
      source_kind: 'redemption',
      redemption_id: 7,
      item_id: 'i',
      version: 1,
      state: 'claimed',
      claimed_by: 1,
      transaction_id: 'redemption:7',
      trade_no: 'internal-row-key',
      clear_quota: '4656100',
      refund: money('931'),
      redemption_estimate: {
        online_price: money('1000'),
        regular_usage: money('69'),
        refund: money('931'),
      },
      allowed_actions: ['receipt'],
    },
  ])
  post.mockImplementation(async () => ok({}))
  await userEvent.click(
    await screen.findByRole('button', { name: 'Record offline transfer' })
  )
  expect(screen.queryByLabelText('Original payment ID')).toBeNull()
  expect(screen.queryByText('internal-row-key')).toBeNull()
  expect(screen.queryByText('Merchant account')).toBeNull()
  await userEvent.selectOptions(
    screen.getByLabelText('Offline transfer status'),
    'succeeded'
  )
  await userEvent.type(
    screen.getByLabelText('Offline transfer reference'),
    'bank-123'
  )
  await userEvent.type(screen.getByLabelText('Currency'), 'CNY')
  await userEvent.type(screen.getByLabelText('Amount in minor units'), '931')
  await userEvent.type(
    screen.getByLabelText('Evidence reference'),
    'receipt-123'
  )
  fireEvent.change(screen.getByLabelText('Verification time'), {
    target: { value: '2026-11-28T12:00' },
  })
  await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/user/2/refunds/r-1234/items/i/receipt',
      expect.objectContaining({
        transaction_id: 'redemption:7',
        provider_refund_id: 'bank-123',
        observed_state: 'succeeded',
        amount_minor: '931',
        currency: 'CNY',
      }),
      expect.anything()
    )
  )
})

it('uses the configured wallet display while preserving original payment currency and cent rounding', async () => {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'CNY',
      usdExchangeRate: 7,
    },
  })
  setup(true, true, undefined, {
    wallet_balance_quota: '4937930',
    clear_quota: '4937930',
    cash_totals: [money('987')],
    blockers: [],
    items: [
      {
        source_kind: 'topup',
        trade_no: 'paid-order',
        clear_quota: '4937930',
        consumed_quota: '62070',
        price_numerator: '1',
        price_denominator: '5000',
        paid: money('1000'),
        occupied: money('0'),
        refund: money('987'),
      },
    ],
  })
  expect(
    await screen.findByText('Wallet credit balance · ¥69.13')
  ).toBeVisible()
  const summary = screen.getByText('paid-order', { selector: 'summary' })
  expect(summary).toHaveTextContent('Cash refund · CNY 9.87')
  expect(summary).toHaveTextContent('Original payment received · CNY 10.00')
  await userEvent.click(summary)
  expect(screen.getByText('CNY 0.13')).toBeVisible()
  expect(screen.getByText('CNY 1.00 per ¥7 in wallet credit')).toBeVisible()
  expect(screen.getByText('¥0.86898')).toBeVisible()
})

it('keeps a generic unknown credit distinct from a verified redemption in token display mode', async () => {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'TOKENS',
      quotaPerUnit: 1000,
    },
  })
  setup(false, true, undefined, {
    wallet_balance_quota: '83',
    blockers: [{ code: 'FUNDING_EVIDENCE_MISSING' }],
    cash_totals: [],
    items: [{ source_kind: 'unknown', clear_quota: '83' }],
  })
  expect(await screen.findByText(/do not link this balance/)).toBeVisible()
  expect(screen.getByText('Wallet credit balance · $0.083')).toBeVisible()
  expect(screen.queryByText(/original purchase order/)).not.toBeInTheDocument()
  expect(screen.queryByText('No refundable cash')).not.toBeInTheDocument()
})
it('recovers a lost confirmation with the same key and does not resend cash', async () => {
  verify.mockResolvedValue({ proof_token: 'proof' })
  const { get, post } = setup()
  await screen.findByText(/CNY 500\.00/)
  expect(
    screen.getByText(/Confirmation freezes the displayed wallet credits/)
  ).toBeVisible()
  await userEvent.type(screen.getByLabelText('Refund reason'), '客服处理')
  await userEvent.click(
    screen.getByRole('button', { name: 'Confirm wallet refund' })
  )
  await screen.findByText(/r-1234/)
  const confirms = post.mock.calls.filter(
    ([url]) => url === '/api/user/2/refunds'
  )
  expect(confirms).toHaveLength(1)
  await waitFor(() =>
    expect(
      get.mock.calls.some(
        ([, c]) =>
          (c?.params as { operation_key?: string } | undefined)
            ?.operation_key === confirms[0][2]?.headers?.['Idempotency-Key']
      )
    ).toBe(true)
  )
  expect(verify.mock.calls[0][0]).toMatchObject({
    scope: 'admin.user.refund',
    context: { user_id: 2, quote_digest: 'digest' },
  })
  expect(screen.getByText(/Quota originally frozen/)).toBeInTheDocument()
})

it('records an unknown channel outcome without inventing a refund ID, amount or date', async () => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, role: 100, username: 'operator' })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: {} } })
  render(
    <RefundCommandForm
      userId={2}
      record={{
        refund_id: 'r',
        state: 'processing',
        user_id: '2',
        version: 3,
        clear_quota: '600',
        created_at: 1,
        reason: 'refund',
        allowed_actions: [],
      }}
      item={{
        item_id: 'i',
        state: 'claimed',
        source_kind: 'topup',
        clear_quota: '600',
        version: 2,
        claimed_by: '1',
        allowed_actions: ['receipt', 'cancel'],
      }}
      onDone={async () => {}}
    />
  )
  await userEvent.click(screen.getByRole('button', { name: 'Verify receipt' }))
  await userEvent.type(
    screen.getByLabelText('Evidence reference'),
    'provider-check-pending-1'
  )
  await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  const [url, body] = post.mock.calls[0]
  expect(url).toBe('/api/user/2/refunds/r/items/i/receipt')
  expect(body).toMatchObject({
    observed_state: 'unknown',
    expected_version: 2,
    evidence_ref: 'provider-check-pending-1',
  })
  expect(body).not.toHaveProperty('observed_at')
})

it.each(['pending', 'claimed'])(
  'requires a channel failure check only after payment is claimed (%s)',
  async (state) => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, role: 100, username: 'operator' })
    const post = vi.spyOn(api, 'post').mockResolvedValue(ok({}))
    render(
      <RefundCommandForm
        userId={2}
        record={{
          refund_id: 'r',
          user_id: '2',
          reason: 'refund',
          state: 'processing',
          clear_quota: '600',
          created_at: 1,
          version: 3,
          allowed_actions: [],
        }}
        item={{
          item_id: 'i',
          source_kind: 'topup',
          state,
          clear_quota: '600',
          version: 2,
          claimed_by: state === 'claimed' ? '1' : '0',
          allowed_actions: ['cancel'],
        }}
        onDone={async () => {}}
      />
    )
    await userEvent.click(
      screen.getByRole('button', { name: 'Cancel unpaid item' })
    )
    await userEvent.type(
      screen.getByLabelText('Reason'),
      'requested cancellation'
    )
    await userEvent.type(
      screen.getByLabelText('Evidence reference'),
      'channel-record'
    )
    const payload: Record<string, unknown> = {
      reason: 'requested cancellation',
      evidence_ref: 'channel-record',
      expected_version: 2,
    }
    if (state === 'claimed') {
      await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))
      expect(post).not.toHaveBeenCalled()
      await userEvent.type(
        screen.getByLabelText('Original payment ID'),
        'original-1'
      )
      const observedAt = '2026-11-20T12:00'
      fireEvent.change(screen.getByLabelText('Verification time'), {
        target: { value: observedAt },
      })
      await userEvent.click(screen.getByRole('checkbox'))
      Object.assign(payload, {
        observed_state: 'failed',
        transaction_id: 'original-1',
        observed_at: new Date(observedAt).getTime() / 1000,
      })
    } else {
      expect(
        screen.queryByLabelText('Original payment ID')
      ).not.toBeInTheDocument()
      expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
    }
    await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/user/2/refunds/r/items/i/cancel',
        payload,
        expect.anything()
      )
    )
  }
)

it('matches the original transaction without accepting a manually stated payment amount', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue(ok({}))
  render(
    <RefundCommandForm
      userId={2}
      topUpID='12'
      tradeNo='order-12'
      historicalPayment
      onDone={async () => {}}
    />
  )
  await userEvent.click(
    screen.getByRole('button', { name: 'Match original payment' })
  )
  expect(screen.getByLabelText('Order number')).toHaveValue('order-12')
  expect(screen.queryByLabelText('Amount in minor units')).toBeNull()
  await userEvent.type(screen.getByLabelText('Original payment ID'), 'pay-123')
  await userEvent.type(
    screen.getByLabelText('Evidence reference'),
    'channel-12'
  )
  await userEvent.type(screen.getByLabelText('Reason'), 'verify before refund')
  await userEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/user/2/refunds/evidence',
      {
        kind: 'historical_payment',
        top_up_id: 12,
        reason: 'verify before refund',
        historical_payment: {
          top_up_id: 12,
          trade_no: 'order-12',
          transaction_id: 'pay-123',
          evidence_ref: 'channel-12',
        },
      },
      expect.anything()
    )
  )
})

it('copies an itemized customer quote with original currency, usage, fee and net amounts', async () => {
  const copy = vi.spyOn(clipboard, 'copyToClipboard').mockResolvedValue(true)
  const usd = (minor: string) => ({ ...money(minor), currency: 'USD' })
  setup(true, true, undefined, {
    gross_totals: [money('89534'), usd('100')],
    fee_totals: [money('2686'), usd('3')],
    cash_totals: [money('86848'), usd('97')],
    fee_rate_bps: 300,
    items: [
      {
        source_kind: 'topup',
        trade_no: 'purchase-A',
        clear_quota: '497672549',
        price_numerator: '1',
        price_denominator: '5000',
        consumed_quota: '2327451',
        paid: money('90000'),
        occupied: money('0'),
        gross_refund: money('89534'),
        fee: money('2686'),
        refund: money('86848'),
        provider_account: 'merchant-secret',
        evidence_ref: 'private-evidence',
      },
      {
        source_kind: 'topup',
        trade_no: 'purchase-B',
        clear_quota: '500000',
        consumed_quota: '0',
        paid: usd('110'),
        occupied: usd('10'),
        gross_refund: usd('100'),
        fee: usd('3'),
        refund: usd('97'),
      },
      { source_kind: 'gift', clear_quota: '2500000' },
    ],
  })
  await userEvent.click(
    await screen.findByRole('button', { name: 'Copy refund explanation' })
  )
  const explanation = copy.mock.calls[0][0]
  for (const fragment of [
    'Hello, your estimated refund is CNY 868.48 / USD 0.97.',
    'This is a refund estimate.',
    'CNY 895.34 − CNY 26.86 = CNY 868.48',
    'Refund after fees · CNY 868.48 / USD 0.97',
    'Order number · purchase-A',
    'Original payment received · CNY 900.00',
    'Original price · CNY 1.00 per $1 in wallet credit',
    'Used wallet credit · $4.654902',
    'Usage at the regular price · CNY 4.66',
    'Refund before fees · CNY 895.34',
    'Refund fee (3%) · CNY 26.86',
    'Order number · purchase-B',
    'Prior refunds, fees and chargebacks · USD 0.10',
    'Gift credits have no cash refund value.',
  ]) {
    expect(explanation).toContain(fragment)
  }
  expect(explanation).not.toMatch(
    /merchant-secret|private-evidence|Rebate|客服处理/
  )
})

it('copies the recorded payout separately and registers a manually sent payment with one click', async () => {
  const copy = vi.spyOn(clipboard, 'copyToClipboard').mockResolvedValue(true)
  const { post } = setup(
    true,
    true,
    [
      {
        item_id: 'i-2',
        source_kind: 'redemption',
        redemption_id: 7,
        state: 'pending',
        version: 4,
        clear_quota: '4656100',
        consumed_quota: '343900',
        redemption_estimate: {
          online_price: money('1000'),
          regular_usage: money('69'),
          refund: money('903'),
        },
        gross_refund: money('931'),
        fee: money('28'),
        refund: money('903'),
        allowed_actions: ['claim', 'receipt', 'mark-paid', 'cancel'],
      },
    ],
    undefined,
    {
      gross_totals: [money('931')],
      fee_totals: [money('28')],
      fee_rate_bps: 300,
      cash_totals: [money('903')],
      paid_totals: [],
    }
  )
  post.mockResolvedValue(ok({}))
  await userEvent.click(
    await screen.findByRole('button', { name: 'Copy refund explanation' })
  )
  const explanation = copy.mock.calls[0][0]
  expect(explanation).toContain('Status · Processing')
  expect(explanation).toContain('Originally quoted refund · CNY 9.03')
  expect(explanation).toContain('Refunded · None')
  expect(explanation).toContain('Credit from a redemption code · #7')
  expect(explanation).toContain('Price for the same online top-up · CNY 10.00')
  expect(explanation).not.toMatch(/Original payment received|客服处理|verify/i)
  expect(
    screen.queryByRole('button', { name: 'Claim payment' })
  ).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'Refunded' }))
  expect(post).toHaveBeenCalledWith(
    '/api/user/2/refunds/r-1234/items/i-2/mark-paid',
    { expected_version: 4 },
    expect.objectContaining({
      headers: expect.objectContaining({
        'Idempotency-Key': expect.any(String),
      }),
    })
  )
})

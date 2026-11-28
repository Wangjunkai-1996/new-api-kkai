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
import { useAuthStore } from '@/stores/auth-store'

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
  quoteFields?: Record<string, unknown>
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
    wallet_balance_quota: '50',
    clear_quota: '0',
    items: [
      {
        source_kind: 'topup',
        trade_no: 'used-at-original-rate',
        clear_quota: '50',
        consumed_quota: '950',
        price_numerator: '100',
        price_denominator: '1',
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
  expect(screen.getByText('CNY 900.00')).toBeVisible()
  expect(screen.getByText('950')).toBeVisible()
  expect(
    screen.getByText(
      'Usage priced at the original rate has used up this payment.'
    )
  ).toBeVisible()
  expect(screen.getByText('Current Balance · 50 Quota units')).toBeVisible()
  await userEvent.type(screen.getByLabelText('Refund reason'), '客服处理')
  expect(
    screen.getByRole('button', { name: 'Confirm wallet refund' })
  ).toBeDisabled()
  expect(verify).not.toHaveBeenCalled()
})

it('shows the evidence blockers without settlement controls for a read-only admin', async () => {
  setup(false, false)
  await screen.findByText(/how much of each payment is left/)
  expect(screen.getByText(/Unverified payment/)).toBeVisible()
  expect(screen.getByText('Current Balance · 50 Quota units')).toBeVisible()
  expect(
    screen.getByText('Wallet credits to freeze · 0 Quota units')
  ).toBeVisible()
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
  expect(
    within(rows[0]).getByText('9007199254740993 Quota units')
  ).toBeVisible()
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
  expect(screen.getByText('Current Balance · -3 Quota units')).toBeVisible()
  expect(
    screen.getByText('Wallet credits to freeze · 0 Quota units')
  ).toBeVisible()
  expect(screen.getByText('Cash refund').parentElement).toHaveTextContent(
    'Cash refund · —'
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
it('recovers a lost confirmation with the same key and does not resend cash', async () => {
  verify.mockResolvedValue({ proof_token: 'proof' })
  const { get, post } = setup()
  await screen.findByText(/CNY 500\.00/)
  expect(screen.getByText(/Finance issues the refunds/)).toBeVisible()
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

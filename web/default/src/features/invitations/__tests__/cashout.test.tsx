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

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { StrictMode, type ReactNode } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { CashoutAdminDialog } from '../cashout/admin-dialog'
import { CashoutEvidence } from '../cashout/admin-evidence'
import { AdminCashoutPolicy } from '../cashout/admin-policy'
import { AdminCashoutReceipt } from '../cashout/admin-receipt'
import {
  cashoutAdminPath,
  cashoutUserPath,
  type CashoutCapabilities,
  type CashoutDetail,
} from '../cashout/api'
import { CashoutNotifications } from '../cashout/notifications'
import { CashoutApplication } from '../cashout/user-application'
import { CashoutUserDetail } from '../cashout/user-detail'
import { RebateApprovals } from '../components/admin/rebate-approvals'
import { RebateRequests } from '../components/user/rebate-requests'
import { RebateTransfer } from '../components/user/rebate-transfer'

const verification = vi.hoisted(() => vi.fn())
vi.mock('@/features/auth/secure-verification', () => ({
  SecureVerificationDialog: () => null,
  useSecureVerification: () => ({
    requestVerification: verification,
    cancel: vi.fn(),
    isActive: false,
    dialogProps: {},
  }),
}))

const capabilities: CashoutCapabilities = {
  canApply: true,
  hasCashHistory: false,
  channels: ['wechat', 'alipay'],
  policyVersion: '7',
  noticeVersion: '4',
  notice: 'Test notice',
  reasonCode: undefined,
}
const quote = {
  quoteId: 'Q42',
  quoteVersion: 1,
  recordCount: 2,
  policyVersion: '7',
  creditDisplay: '$13.10',
  grossMinor: 1000,
  deductionMinor: 10,
  cashMinor: 990,
  currency: 'CNY',
  channels: ['wechat', 'alipay'],
  expiresAt: '2099-01-01T00:00:00Z',
}
const order: CashoutDetail = {
  cashoutId: 'TX1227026',
  cashStatus: 'paid',
  version: 7,
  channel: 'alipay',
  cashMinor: 990,
  refundPaused: false,
  payeeNameMasked: '李*',
  createdAt: '2026-12-27T14:00:00+08:00',
  settledAt: '2026-12-27T14:46:00+08:00',
  allowedActions: ['user-receipt', 'feedback'],
}
const payment = {
  paidAt: '2026-12-27T14:45:00+08:00',
  transactionId: '000202612276027',
  paidMinor: 990,
  receiptNo: 'INTERNAL-2',
}
const attempt: CashoutDetail = {
  ...order,
  cashStatus: 'paying',
  isOperator: true,
  reportedPaid: true,
  attemptId: 'A5',
  proofId: 'P8',
  proofVersion: 1,
  receiptVersion: 2,
  copyVersion: 3,
}
const path = `${cashoutUserPath}/${order.cashoutId}`
const success = (data: unknown) => ({ data: { success: true, data } })
const mockImage = {
  data: new Blob(['mock'], { type: 'image/png' }),
  headers: { 'x-cashout-preview': 'preview-3' },
}
const revoke = vi.fn()
let client: QueryClient

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 4, username: 'user', role: 1 })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL() {
        return 'blob:test-image'
      }
      static revokeObjectURL = revoke
    }
  )
})
afterEach(() => {
  client.clear()
  sessionStorage.clear()
  useAuthStore.getState().auth.reset()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  revoke.mockClear()
})
function mount(children: ReactNode) {
  return render(
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  )
}

test('balance confirmation keeps its original batch when more rebates become eligible', async () => {
  let available = { amount: 1310, recordIds: [1, 3] }
  vi.spyOn(api, 'get').mockImplementation(async (url) =>
    success(url.endsWith('available-rebates') ? available : quote)
  )
  const post = vi.spyOn(api, 'post').mockResolvedValue(success({ id: 7 }))
  const user = userEvent.setup()
  mount(<RebateTransfer cashEnabled capabilities={capabilities} />)
  await screen.findByText('$13.1')
  await screen.findByText(/2 eligible for cashout .*9\.90/)
  await user.click(screen.getByRole('button', { name: 'Transfer to Balance' }))
  expect(screen.getByRole('alertdialog')).toHaveTextContent(/forfeits .*9\.90/)
  available = { amount: 1450, recordIds: [1, 3, 5] }
  await act(async () => {
    await client.refetchQueries({
      queryKey: ['kkai', 'invitations', 'available-rebates', 4],
    })
  })
  await user.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/invitations/api/invitations/rebate-requests',
      { amount: 1310, rebateRecordIds: [1, 3] },
      expect.anything()
    )
  )
})

test.each(['wechat', 'alipay'])(
  'uploads a consented %s profile and applies using only server references',
  async (channel) => {
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValueOnce(success(quote))
      .mockResolvedValueOnce(
        success({ profileId: 'PR5', profileVersion: 3, payeeNameMasked: '李*' })
      )
      .mockResolvedValueOnce(
        success({ ...order, cashStatus: 'pending_review' })
      )
    const user = userEvent.setup()
    mount(
      <StrictMode>
        <CashoutApplication capabilities={capabilities} onClose={vi.fn()} />
      </StrictMode>
    )
    await user.selectOptions(
      await screen.findByLabelText('Collection channel'),
      channel
    )
    await user.type(screen.getByLabelText('Payee name'), '李华')
    const upload = screen.getByLabelText('Collection QR code')
    const submit = screen.getByRole('button', {
      name: 'Review cashout application',
    })
    fireEvent.change(upload, {
      target: {
        files: [new File(['bad'], 'x.svg', { type: 'image/svg+xml' })],
      },
    })
    expect(
      screen.getByText('Choose a readable PNG or JPEG image.')
    ).toBeInTheDocument()
    fireEvent.change(upload, {
      target: { files: [new File(['mock'], 'QR.png', { type: 'image/png' })] },
    })
    expect(submit).toBeDisabled()
    await user.click(screen.getByRole('checkbox'))
    await user.click(submit)
    await screen.findByText('李*')
    expect(screen.queryByDisplayValue('李华')).not.toBeInTheDocument()
    const profile = post.mock.calls[1]?.[1] as FormData
    expect(Object.fromEntries(profile.entries())).toEqual({
      quoteId: 'Q42',
      quoteVersion: '1',
      channel,
      payeeName: '李华',
      file: expect.any(File),
      consent: 'true',
      noticeVersion: '4',
    })
    expect(revoke).toHaveBeenCalledWith('blob:test-image')
    await user.click(
      screen.getByRole('button', { name: 'Confirm cashout application' })
    )
    await screen.findByText(/TX1227026/)
    expect(post).toHaveBeenLastCalledWith(
      cashoutUserPath,
      {
        quoteId: 'Q42',
        quoteVersion: 1,
        profileId: 'PR5',
        profileVersion: 3,
        channel,
        policyVersion: '7',
      },
      expect.objectContaining({
        headers: { 'Idempotency-Key': expect.any(String) },
      })
    )
    expect(post).toHaveBeenCalledTimes(3)
  }
)

test('an unresolved request checks the original operation without issuing another application', async () => {
  sessionStorage.setItem(`pending-cashout:4:${cashoutUserPath}:new`, 'saved-12')
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(success({ state: 'unknown' }))
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce(success({ state: 'unknown' }))
    .mockResolvedValueOnce(success({ state: 'succeeded', result: order }))
  const user = userEvent.setup()
  mount(<CashoutApplication capabilities={capabilities} onClose={vi.fn()} />)
  await user.click(screen.getByRole('button', { name: 'Check result' }))
  expect(get).toHaveBeenCalledWith(
    `${cashoutUserPath}/operations/saved-12`,
    expect.anything()
  )
  expect(post).toHaveBeenCalledWith(
    `${cashoutUserPath}/operations/saved-12/resolve`,
    {},
    expect.objectContaining({ headers: { 'Idempotency-Key': 'saved-12' } })
  )
  await user.click(await screen.findByRole('button', { name: 'Check result' }))
  await screen.findByText(/TX1227026/)
  expect(post).toHaveBeenCalledTimes(1)
})

test('mixed history rejects a legacy response without the version marker', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(
    success({ items: [], total: 0, page: 1, pageSize: 10 })
  )
  mount(<RebateRequests includeCash />)
  await screen.findAllByText('Failed to load rebate requests')
  expect(screen.queryByText('No rebate requests')).not.toBeInTheDocument()
})

test.each(['processing', 'withheld', 'published'])(
  'paid cashout keeps the complete transaction when screenshot state is %s',
  async (receiptImageState) => {
    const row = {
      ...order,
      id: 7,
      userId: 4,
      status: 'completed',
      settlementMethod: 'cash',
      amount: 1310,
      rebateRecordIds: [1, 3],
      issueNote: 'ADMIN-ONLY',
    }
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url.endsWith('rebate-requests')) {
        return success({
          items: [row],
          total: 1,
          page: 1,
          pageSize: 10,
          historyVersion: 2,
        })
      }
      if (url.endsWith('/notifications')) {
        return success({ items: [], unread: 0 })
      }
      if (url === path) return success(order)
      if (url === `${path}/feedback`) return success(null)
      if (url === `${path}/receipt`) {
        return success({
          ...order,
          ...payment,
          currency: 'CNY',
          receiptImageState,
        })
      }
      if (url === `${path}/receipt/image`) return mockImage
      throw new Error('Unexpected request')
    })
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue(success({ ticketId: 9, status: 'pending' }))
    const user = userEvent.setup()
    const view = mount(<RebateRequests includeCash />)
    await user.click(
      await screen.findByRole('button', { name: 'View details' })
    )
    await screen.findByText(payment.transactionId)
    expect(screen.getByText(/(?:14|2):45.*UTC\+08:00/)).toBeInTheDocument()
    expect(screen.getAllByText(/(?:14|2):46.*UTC\+08:00/)).not.toHaveLength(0)
    expect(document.body).not.toHaveTextContent('ADMIN-ONLY')
    expect(document.body).not.toHaveTextContent(payment.receiptNo)
    if (receiptImageState === 'published') {
      await user.click(
        await screen.findByRole('button', { name: 'Enlarge screenshot' })
      )
      const image = screen
        .getByRole('region', { name: 'Redacted payment screenshot' })
        .querySelector('img')
      await user.click(screen.getByRole('button', { name: 'Zoom in' }))
      expect(image).toHaveStyle({ width: '150%' })
      await user.click(screen.getByRole('button', { name: 'Reset' }))
      expect(image).toHaveStyle({ width: '100%' })
      view.unmount()
      expect(revoke).toHaveBeenCalledWith('blob:test-image')
    } else {
      expect(get).not.toHaveBeenCalledWith(
        `${path}/receipt/image`,
        expect.anything()
      )
      await user.click(
        screen.getByRole('button', { name: 'Payment not received' })
      )
      await user.click(screen.getByRole('button', { name: 'Submit feedback' }))
      expect(post).toHaveBeenCalledWith(
        `${path}/feedback`,
        { reasonCode: 'not_received', expectedVersion: 7 },
        expect.anything()
      )
    }
    expect(
      JSON.stringify(
        client
          .getQueryCache()
          .getAll()
          .map((q) => q.state.data)
      )
    ).not.toContain(payment.transactionId)
  }
)

test('receipt amount must match exactly and channel transaction IDs retain leading zeroes', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(mockImage)
  const onSubmit = vi.fn()
  const user = userEvent.setup()
  mount(
    <AdminCashoutReceipt
      detail={attempt}
      path='/admin/TX1227026'
      onSubmit={onSubmit}
      disabled={false}
    />
  )
  const submit = screen.getByRole('button', { name: 'Record payment receipt' })
  await user.type(
    screen.getByLabelText('Transaction ID'),
    payment.transactionId
  )
  await user.type(
    screen.getByLabelText('Internal receipt number'),
    payment.receiptNo
  )
  const localTime = '2025-01-09T14:12:34'
  fireEvent.change(screen.getByLabelText('Actual payment time'), {
    target: { value: localTime },
  })
  await user.click(screen.getByRole('checkbox'))
  const amount = screen.getByLabelText('Amount paid (CNY)')
  await user.type(amount, '9.91')
  expect(submit).toBeDisabled()
  await user.clear(amount)
  await user.type(amount, '9.90')
  expect(submit).toBeDisabled()
  fireEvent.load(await screen.findByAltText('Original payment screenshot'))
  await waitFor(() => expect(submit).toBeEnabled())
  await user.click(submit)
  await waitFor(() =>
    expect(onSubmit).toHaveBeenCalledWith({
      ...payment,
      paidAt: new Date(localTime).toISOString(),
      proofId: 'P8',
      proofVersion: 1,
      accountConfirmed: true,
    })
  )
})

test('settlement requires the current receipt and a loaded, acknowledged server preview', async () => {
  const run = vi.fn()
  vi.spyOn(api, 'get').mockImplementation(async (url) =>
    url.endsWith('/attempt')
      ? success({ attemptId: 'A5', expectedVersion: 7, receipt: payment })
      : mockImage
  )
  const user = userEvent.setup()
  mount(
    <CashoutEvidence
      detail={attempt}
      path='/admin/TX1227026'
      disabled={false}
      allowed={(action) => action === 'settle'}
      run={run}
    />
  )
  const button = screen.getByRole('button', {
    name: 'Confirm payment and settle',
  })
  const check = screen.getByRole('checkbox')
  expect(check).toBeDisabled()
  await screen.findByText(payment.transactionId)
  fireEvent.load(await screen.findByAltText('Redacted payment screenshot'))
  expect(button).toBeDisabled()
  await user.click(check)
  expect(button).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Refresh preview' }))
  expect(button).toBeDisabled()
  expect(check).not.toBeChecked()
  fireEvent.load(await screen.findByAltText('Redacted payment screenshot'))
  await user.click(check)
  await user.click(button)
  expect(run).toHaveBeenCalledWith('settle', {
    proofVersion: 1,
    receiptVersion: 2,
    copyVersion: 3,
    privacyReviewed: true,
    previewToken: 'preview-3',
  })
})

test.each([false, true])(
  'notification reads and acknowledgements stay in the correct role, admin=%s',
  async (admin) => {
    const base = admin ? cashoutAdminPath : cashoutUserPath
    const get = vi
      .spyOn(api, 'get')
      .mockResolvedValueOnce(
        success({
          unread: 1,
          items: [
            {
              eventId: 'evt-456',
              action: admin ? 'create' : 'settle',
              cashoutId: order.cashoutId,
              createdAt: order.createdAt,
            },
          ],
        })
      )
      .mockResolvedValue(success({ items: [], unread: 0 }))
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue(success({ read: true }))
    const open = vi.fn()
    const user = userEvent.setup()
    mount(<CashoutNotifications admin={admin} onOpen={open} />)
    await screen.findByText('Unread updates (1)')
    expect(get).toHaveBeenCalledWith(`${base}/notifications`, expect.anything())
    expect(
      screen.getByText(admin ? /New cashout application/ : /Paid/)
    ).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'View details' }))
    expect(open).toHaveBeenCalledWith(order.cashoutId)
    expect(post).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Mark as read' }))
    expect(post).toHaveBeenCalledWith(
      `${base}/notifications-read`,
      { eventId: 'evt-456' },
      expect.objectContaining({
        headers: { 'Idempotency-Key': expect.any(String) },
      })
    )
    await waitFor(() =>
      expect(screen.queryByText('Unread updates (1)')).not.toBeInTheDocument()
    )
  }
)

test('withdraw uses the current order version and is disabled during refund review', async () => {
  let paused = true
  vi.spyOn(api, 'get').mockImplementation(async () =>
    success({
      ...order,
      cashStatus: 'pending_review',
      refundPaused: paused,
      allowedActions: ['withdraw'],
    })
  )
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(success({ cashStatus: 'withdrawn' }))
  const user = userEvent.setup()
  mount(<CashoutUserDetail id={order.cashoutId} onClose={vi.fn()} />)
  await screen.findByText('Cashout paused for a related refund.')
  expect(
    screen.queryByRole('button', { name: 'Withdraw application' })
  ).not.toBeInTheDocument()
  paused = false
  await act(async () => {
    await client.refetchQueries({
      queryKey: ['kkai', 'invitations', 'cashout-user-detail'],
    })
  })
  await user.click(
    await screen.findByRole('button', { name: 'Withdraw application' })
  )
  await user.click(screen.getByRole('button', { name: 'Confirm withdrawal' }))
  expect(post).toHaveBeenCalledWith(
    `${path}/withdraw`,
    { expectedVersion: 7 },
    expect.anything()
  )
})

test('changing roles closes the application and releases the collection image', async () => {
  vi.spyOn(api, 'get').mockResolvedValue(success(quote))
  vi.spyOn(api, 'post').mockResolvedValue(success(quote))
  const user = userEvent.setup()
  mount(
    <RebateTransfer
      cashEnabled
      balanceEnabled={false}
      capabilities={capabilities}
    />
  )
  await screen.findByText(/eligible for cashout/)
  await user.click(screen.getByRole('button', { name: 'Apply for cashout' }))
  await user.type(await screen.findByLabelText('Payee name'), '李华')
  await user.upload(
    screen.getByLabelText('Collection QR code'),
    new File(['test'], 'code.png', { type: 'image/png' })
  )
  await screen.findByAltText('Collection QR code')
  await act(async () =>
    useAuthStore.getState().auth.setUser({ id: 4, username: 'user', role: 10 })
  )
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(revoke).toHaveBeenCalledWith('blob:test-image')
})

test('the cashout queue has its own filters, with no balance actions or batch selection', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === `${cashoutAdminPath}/capabilities`) {
      return success({ canList: true, canReview: true })
    }
    if (url === `${cashoutAdminPath}/notifications`) {
      return success({ items: [], unread: 0 })
    }
    if (url === cashoutAdminPath) {
      return success({
        page: 1,
        pageSize: 20,
        total: 1,
        pendingCount: 1,
        items: [{ ...order, userId: 77, cashStatus: 'pending_review' }],
      })
    }
    if (url.endsWith('rebate-requests')) {
      return success({
        items: [{ settlementMethod: 'cash' }],
        total: 1,
        page: 1,
        pageSize: 20,
      })
    }
    return success({ available: false })
  })
  const user = userEvent.setup()
  mount(<RebateApprovals />)
  await screen.findAllByText('Failed to load rebate requests')
  expect(screen.getByRole('button', { name: 'Approve and Pay' })).toBeDisabled()
  await user.click(await screen.findByRole('button', { name: 'Cashouts (1)' }))
  await screen.findByText(order.cashoutId)
  expect(
    screen.queryByRole('button', { name: 'Approve and Pay' })
  ).not.toBeInTheDocument()
  expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
  await user.selectOptions(screen.getByLabelText('Filter by status'), 'closed')
  await user.type(screen.getByLabelText('User ID'), '77')
  await user.click(screen.getByRole('button', { name: 'Search' }))
  expect(get).toHaveBeenCalledWith(
    cashoutAdminPath,
    expect.objectContaining({
      params: { cashStatus: 'closed', page: 1, pageSize: 20, userId: 77 },
    })
  )
})

test('editing a mask discards the preview and submits normalized rectangles for server processing', async () => {
  const run = vi.fn()
  vi.spyOn(api, 'get').mockImplementation(async (url) =>
    url.endsWith('/attempt')
      ? success({ attemptId: 'A5', expectedVersion: 7, receipt: payment })
      : mockImage
  )
  const user = userEvent.setup()
  mount(
    <CashoutEvidence
      detail={attempt}
      path='/admin/TX1227026'
      disabled={false}
      allowed={(action) => action === 'settle' || action === 'redactions'}
      run={run}
    />
  )
  fireEvent.load(await screen.findByAltText('Original payment screenshot'))
  fireEvent.load(await screen.findByAltText('Redacted payment screenshot'))
  await screen.findByText(payment.transactionId)
  await user.click(screen.getByRole('checkbox'))
  expect(
    screen.getByRole('button', { name: 'Confirm payment and settle' })
  ).toBeEnabled()
  await user.click(screen.getByRole('button', { name: 'Add mask' }))
  expect(
    screen.queryByRole('button', { name: 'Confirm payment and settle' })
  ).not.toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('Left (%)'), {
    target: { value: '25' },
  })
  await user.click(
    screen.getByRole('button', { name: 'Generate redacted preview' })
  )
  expect(run).toHaveBeenCalledWith('redactions', {
    proofVersion: 1,
    receiptVersion: 2,
    rects: [{ x: 0.25, y: 0.1, width: 0.4, height: 0.1 }],
  })
})

test.each(['paid', 'uncertain', 'disconnected'])(
  'collection access and payment confirmation for a payer without reconciliation rights, result=%s',
  async (outcome) => {
    const confirmed = outcome !== 'disconnected'
    let hidden = false
    const root = `${cashoutAdminPath}/${order.cashoutId}`
    const user = userEvent.setup()
    let claimed = false
    let reported = false
    verification.mockResolvedValue({ proof_token: 'verified-proof' })
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === root) {
        if (!claimed) {
          return success({
            ...order,
            cashStatus: 'awaiting_payment',
            userId: 8,
            allowedActions: ['claim'],
            verificationDigest: 'order-context',
          })
        }
        if (hidden) {
          return success({
            ...order,
            cashStatus: 'reconciling',
            version: 9,
            attemptId: 'A5',
            isOperator: true,
            allowedActions: ['report-paid'],
          })
        }
        return success({
          ...order,
          cashStatus: 'paying',
          version: reported ? 9 : 8,
          userId: 8,
          attemptId: 'A5',
          isOperator: true,
          reportedPaid: reported,
          account: 'A',
          allowedActions: reported
            ? ['proofs']
            : ['collection', 'report-paid', 'hide-collection'],
        })
      }
      if (url === `${root}/collection`) {
        return success({
          payeeName: '李华',
          account: 'A',
          expiresAt: '2099-01-01T00:00:00Z',
        })
      }
      if (url === `${root}/collection/image`) return mockImage
      if (url.includes('/operations/')) {
        return success({ state: 'succeeded', result: { attemptId: 'A5' } })
      }
      throw new Error('Unexpected request')
    })
    const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === `${root}/claim`) {
        claimed = true
        if (!confirmed) throw new Error('Connection interrupted')
        return success({ cashStatus: 'paying', version: 8, attemptId: 'A5' })
      }
      if (url === `${root}/hide-collection`) {
        hidden = true
        return success({ cashStatus: 'reconciling', version: 9 })
      }
      if (url === `${root}/report-paid`) {
        reported = true
        return success({ cashStatus: 'paying', version: 9 })
      }
      throw new Error('Unexpected action')
    })
    mount(<CashoutAdminDialog id={order.cashoutId} onClose={vi.fn()} />)
    await user.click(
      await screen.findByRole('button', { name: 'Verify and claim payment' })
    )
    expect(post).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Confirm' }))
    expect(verification).toHaveBeenCalledWith(
      expect.objectContaining({
        scope: 'admin.invitation.cashout',
        context: { action: 'claim', digest: 'order-context' },
      })
    )
    expect(post).toHaveBeenCalledWith(
      `${root}/claim`,
      { expectedVersion: 7 },
      expect.objectContaining({
        headers: {
          'Idempotency-Key': expect.any(String),
          'X-Security-Proof': 'verified-proof',
        },
      })
    )
    if (!confirmed) {
      await screen.findByText(
        'Check the original channel statement. Do not scan or pay again.'
      )
      expect(get).not.toHaveBeenCalledWith(
        `${root}/collection`,
        expect.anything()
      )
      expect(post).toHaveBeenCalledTimes(1)
      return
    }
    const qr = await screen.findByAltText('Collection QR code')
    expect(screen.getByText(/李华/)).toBeInTheDocument()
    expect(screen.queryByText('Payment account')).not.toBeInTheDocument()
    fireEvent.load(qr)
    if (outcome === 'uncertain') {
      await user.click(
        screen.getByRole('button', { name: 'Move to reconciliation' })
      )
      await screen.findByText(
        'Check the original channel statement. Do not scan or pay again.'
      )
      expect(post).toHaveBeenLastCalledWith(
        `${root}/hide-collection`,
        { attemptId: 'A5', expectedVersion: 8 },
        expect.anything()
      )
      expect(post).toHaveBeenCalledTimes(2)
      expect(
        screen.queryByAltText('Collection QR code')
      ).not.toBeInTheDocument()
      expect(revoke).toHaveBeenCalledWith('blob:test-image')
      return
    }
    const report = screen.getByRole('button', {
      name: 'Paid, upload screenshot',
    })
    expect(report).toBeDisabled()
    await user.click(screen.getByRole('checkbox'))
    await user.click(report)
    await screen.findByLabelText('Payment success screenshot')
    expect(post).toHaveBeenLastCalledWith(
      `${root}/report-paid`,
      { attemptId: 'A5', expectedVersion: 8 },
      expect.anything()
    )
    expect(screen.queryByAltText('Collection QR code')).not.toBeInTheDocument()
    expect(revoke).toHaveBeenCalledWith('blob:test-image')
    expect(
      JSON.stringify(
        client
          .getQueryCache()
          .getAll()
          .map((q) => q.state.data)
      )
    ).not.toContain('李华')
  }
)

test('paid screenshot replacement audits the original, binds the grant to the new masks and verifies only the new preview', async () => {
  const root = `${cashoutAdminPath}/${order.cashoutId}`
  const user = userEvent.setup()
  let regenerated = false
  let published = false
  verification.mockResolvedValue({ proof_token: 'verify-publish' })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === root) {
      return success({
        ...order,
        userId: 8,
        receiptImageState: published ? 'published' : 'withheld',
        version: 7 + Number(regenerated) + Number(published),
        attemptId: 'A5',
        proofId: 'P8',
        proofVersion: 1,
        receiptVersion: 2,
        copyVersion: regenerated ? 4 : 3,
        verificationDigest: regenerated ? 'new-digest' : 'old-digest',
        allowedActions: published
          ? ['audit-access', 'withhold']
          : [
              'redactions',
              'audit-access',
              ...(regenerated ? ['republish'] : []),
            ],
      })
    }
    if (url === `${root}/proofs/current`) return { data: mockImage.data }
    if (url === `${root}/redactions/current`) {
      return {
        data: mockImage.data,
        headers: { 'x-cashout-preview': 'preview-4' },
      }
    }
    throw new Error('Unexpected image')
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === `${root}/audit-access`) {
      return success({ token: 'read-audit', expiresAt: '2099-01-01T00:00:00Z' })
    }
    if (url === `${root}/redactions`) {
      regenerated = true
      return success({ cashStatus: 'paid', version: 8, copyVersion: 4 })
    }
    if (url === `${root}/republish`) {
      published = true
      return success({ cashStatus: 'paid', version: 9 })
    }
    throw new Error('Unexpected action')
  })
  mount(<CashoutAdminDialog id={order.cashoutId} onClose={vi.fn()} />)
  await user.click(
    await screen.findByRole('button', {
      name: 'View archived payment screenshot',
    })
  )
  expect(get).not.toHaveBeenCalledWith(
    `${root}/proofs/current`,
    expect.anything()
  )
  expect(get).not.toHaveBeenCalledWith(
    `${root}/redactions/current`,
    expect.anything()
  )
  await user.type(screen.getByLabelText('Reason'), 'Privacy check')
  await user.click(screen.getByRole('button', { name: 'Confirm' }))
  fireEvent.load(await screen.findByAltText('Original payment screenshot'))
  expect(get).toHaveBeenCalledWith(
    `${root}/proofs/current`,
    expect.objectContaining({ headers: { 'X-Cashout-Audit': 'read-audit' } })
  )
  await user.click(screen.getByRole('button', { name: 'Add mask' }))
  await user.click(
    screen.getByRole('button', { name: 'Generate redacted preview' })
  )
  expect(post).toHaveBeenCalledWith(
    `${root}/redactions`,
    {
      auditToken: 'read-audit',
      expectedVersion: 7,
      attemptId: 'A5',
      proofVersion: 1,
      receiptVersion: 2,
      rects: [{ x: 0.1, y: 0.1, width: 0.4, height: 0.1 }],
    },
    expect.anything()
  )
  fireEvent.load(await screen.findByAltText('Redacted payment screenshot'))
  expect(
    screen.queryByAltText('Original payment screenshot')
  ).not.toBeInTheDocument()
  await user.type(screen.getByLabelText('Reason'), 'Privacy corrected')
  await user.click(screen.getByRole('checkbox'))
  await user.click(
    screen.getByRole('button', { name: 'Republish redacted screenshot' })
  )
  expect(verification).toHaveBeenCalledWith(
    expect.objectContaining({
      scope: 'admin.invitation.cashout',
      context: { action: 'republish', digest: 'new-digest' },
    })
  )
  expect(post).toHaveBeenCalledWith(
    `${root}/republish`,
    {
      reason: 'Privacy corrected',
      expectedVersion: 8,
      attemptId: 'A5',
      proofVersion: 1,
      receiptVersion: 2,
      copyVersion: 4,
      privacyReviewed: true,
      previewToken: 'preview-4',
    },
    expect.objectContaining({
      headers: {
        'Idempotency-Key': expect.any(String),
        'X-Security-Proof': 'verify-publish',
      },
    })
  )
  await screen.findByRole('button', { name: 'Withhold applicant screenshot' })
  expect(post).toHaveBeenCalledTimes(3)
  expect(
    JSON.stringify(
      client
        .getQueryCache()
        .getAll()
        .map((q) => q.state.data)
    )
  ).not.toContain('read-audit')
})

test('automatic reconciliation only reads, manual resolution seals an undelivered action without repeating payment', async () => {
  const root = `${cashoutAdminPath}/${order.cashoutId}`
  const user = userEvent.setup()
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === root) {
      return success({
        ...order,
        userId: 8,
        cashStatus: 'paying',
        attemptId: 'A5',
        reportedPaid: false,
        isOperator: true,
        allowedActions: ['report-paid'],
      })
    }
    return success({ state: 'unknown' })
  })
  const post = vi
    .spyOn(api, 'post')
    .mockRejectedValueOnce(new Error('Connection interrupted'))
    .mockResolvedValueOnce(success({ state: 'failed' }))
  mount(<CashoutAdminDialog id={order.cashoutId} onClose={vi.fn()} />)
  await user.click(
    await screen.findByRole('button', { name: 'Original payment verified' })
  )
  await user.click(
    screen.getByRole('button', {
      name: 'Confirm payment success and add evidence',
    })
  )
  const check = await screen.findByRole('button', { name: 'Check result' })
  const key = post.mock.calls[0]?.[2]?.headers?.['Idempotency-Key']
  expect(key).toEqual(expect.any(String))
  expect(get).toHaveBeenCalledWith(
    `${cashoutAdminPath}/operations/${key}`,
    expect.anything()
  )
  expect(post).toHaveBeenCalledTimes(1)
  await user.click(check)
  expect(post).toHaveBeenLastCalledWith(
    `${cashoutAdminPath}/operations/${key}/resolve`,
    {},
    expect.objectContaining({ headers: { 'Idempotency-Key': key } })
  )
  await screen.findByText('The cashout request could not be completed.')
  expect(
    screen.getByRole('button', { name: 'Original payment verified' })
  ).toBeEnabled()
  expect(post).toHaveBeenCalledTimes(2)
  expect(get).not.toHaveBeenCalledWith(`${root}/collection`, expect.anything())
})

test.each([{ state: 'pending' }, {}])(
  'a pending or malformed result (%j) must never be sealed',
  async (result) => {
    sessionStorage.setItem(
      `pending-cashout:4:${cashoutUserPath}:new`,
      'waiting-1'
    )
    vi.spyOn(api, 'get').mockResolvedValue(success(result))
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue(success({ state: 'failed' }))
    const user = userEvent.setup()
    mount(<CashoutApplication capabilities={capabilities} onClose={vi.fn()} />)
    await user.click(screen.getByRole('button', { name: 'Check result' }))
    await screen.findByRole('button', { name: 'Check result' })
    expect(post).not.toHaveBeenCalled()
    expect(
      sessionStorage.getItem(`pending-cashout:4:${cashoutUserPath}:new`)
    ).toBe('waiting-1')
  }
)

const freshPolicy = {
  policyVersion: '1',
  rebateCashoutEnabled: false,
  cashoutClaimEnabled: false,
  wechatCashoutEnabled: false,
  alipayCashoutEnabled: false,
  installedChannels: ['wechat', 'alipay'],
  separateApproval: true,
  minMinor: 0,
  maxMinor: 0,
  dailyMinor: 0,
  intervalSeconds: 0,
  notice: '',
  noticeVersion: '',
}

test('first setup pre-fills a valid policy without opening applications or payment claims', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get').mockResolvedValue(success(freshPolicy))
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(success({ ...freshPolicy, policyVersion: '2' }))
  mount(<AdminCashoutPolicy />)
  await user.click(screen.getByRole('button', { name: 'Cashout settings' }))
  expect(await screen.findByLabelText('Minimum cashout (CNY)')).toHaveValue(
    '20'
  )
  expect(screen.getByLabelText('Maximum per cashout (CNY)')).toHaveValue('2000')
  expect(screen.getByLabelText('Daily limit per user (CNY)')).toHaveValue(
    '2000'
  )
  expect(screen.getByLabelText('Application interval (hours)')).toHaveValue(
    '24'
  )
  expect(
    screen.getByLabelText('Allow new cashout applications')
  ).not.toBeChecked()
  expect(
    screen.getByLabelText('Allow admins to claim payments')
  ).not.toBeChecked()
  expect(screen.queryByLabelText('Notice version')).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
  const save = screen.getByRole('button', { name: 'Save' })
  await waitFor(() => expect(save).toBeEnabled())
  await user.click(save)
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post.mock.calls[0][1]).toEqual({
    expectedVersion: 1,
    rebateCashoutEnabled: false,
    cashoutClaimEnabled: false,
    wechatCashoutEnabled: true,
    alipayCashoutEnabled: true,
    separateApproval: false,
    minMinor: 2000,
    maxMinor: 200000,
    dailyMinor: 200000,
    intervalSeconds: 86400,
    notice: expect.stringContaining('QR code'),
    noticeVersion: 'v1',
  })
})

test('custom policy amounts round-trip exactly and editing the notice advances its version', async () => {
  const user = userEvent.setup()
  const saved = {
    ...freshPolicy,
    policyVersion: '8',
    minMinor: 101,
    maxMinor: 120001,
    dailyMinor: 233333,
    intervalSeconds: 301,
    notice: 'Custom policy',
    noticeVersion: 'v2',
    wechatCashoutEnabled: true,
  }
  vi.spyOn(api, 'get').mockResolvedValue(success(saved))
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(success({ ...saved, policyVersion: '9' }))
  mount(<AdminCashoutPolicy />)
  await user.click(screen.getByRole('button', { name: 'Cashout settings' }))
  const min = await screen.findByLabelText('Minimum cashout (CNY)')
  const save = screen.getByRole('button', { name: 'Save' })
  expect(min).toHaveValue('1.01')
  expect(
    screen.getByLabelText('Require separate reviewers and payers')
  ).toBeChecked()
  expect(screen.getByLabelText('Alipay')).not.toBeChecked()
  expect(save).toBeDisabled()
  for (const value of ['0', '2000', '0.001', '1e3', '90071992547409.92']) {
    fireEvent.change(min, { target: { value } })
    await waitFor(() => expect(save).toBeDisabled())
  }
  fireEvent.change(min, { target: { value: '19.99' } })
  await user.click(screen.getByText('Collection privacy notice'))
  const notice = screen.getByLabelText('Collection privacy notice')
  expect(notice).toHaveValue('Custom policy')
  await user.type(notice, ' updated')
  await waitFor(() => expect(save).toBeEnabled())
  await user.click(save)
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post.mock.calls[0][1]).toMatchObject({
    expectedVersion: 8,
    minMinor: 1999,
    maxMinor: 120001,
    dailyMinor: 233333,
    intervalSeconds: 301,
    separateApproval: true,
    notice: 'Custom policy updated',
    noticeVersion: 'v3',
  })
})

test('enabling cashouts requires an available channel and preserves an unchanged notice', async () => {
  const user = userEvent.setup()
  const policy = {
    ...freshPolicy,
    policyVersion: '5',
    noticeVersion: 'existing',
    notice: 'Already approved',
    minMinor: 100,
    maxMinor: 10000,
    dailyMinor: 10000,
    installedChannels: ['wechat'],
  }
  vi.spyOn(api, 'get').mockResolvedValue(success(policy))
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue(success({ ...policy, policyVersion: '6' }))
  mount(<AdminCashoutPolicy />)
  await user.click(screen.getByRole('button', { name: 'Cashout settings' }))
  await user.click(
    await screen.findByLabelText('Allow new cashout applications')
  )
  const save = screen.getByRole('button', { name: 'Save' })
  expect(save).toBeDisabled()
  await user.click(screen.getByLabelText('Alipay'))
  expect(save).toBeDisabled()
  await user.click(screen.getByLabelText('Alipay'))
  await user.click(screen.getByLabelText('WeChat Pay'))
  fireEvent.change(screen.getByLabelText('Application interval (hours)'), {
    target: { value: '1.5' },
  })
  await waitFor(() => expect(save).toBeEnabled())
  await user.click(save)
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post.mock.calls[0][1]).toMatchObject({
    expectedVersion: 5,
    noticeVersion: 'existing',
    notice: 'Already approved',
    intervalSeconds: 5400,
    rebateCashoutEnabled: true,
    cashoutClaimEnabled: false,
    wechatCashoutEnabled: true,
    alipayCashoutEnabled: false,
  })
})

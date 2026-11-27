import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { WalletRefundActivity } from './wallet-refund-activity'

vi.mock('../hooks/use-wallet-payment-flow', () => ({
  useWalletPaymentIdentity: () => ['test', 0, 21, 's'],
}))
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})
it('reads the current wallet and renders only the personal movement fields', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [
          {
            id: '8',
            kind: 'rebate_return',
            quota: '-20',
            created_at: 4,
            customer_name: 'private-customer',
            evidence_ref: 'private-evidence',
          },
        ],
        total: 1,
      },
    },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <WalletRefundActivity />
    </QueryClientProvider>
  )
  expect(get).not.toHaveBeenCalled()
  await userEvent.click(screen.getByText('Refund activity'))
  expect(
    await screen.findByText(/Referral rebate returned after a customer refund/)
  ).toHaveTextContent('-20')
  expect(screen.queryByText(/private-/)).not.toBeInTheDocument()
  expect(get).toHaveBeenCalledWith(
    '/api/user/topup/refund-activity',
    expect.objectContaining({ params: { p: 1, page_size: 10 } })
  )
})

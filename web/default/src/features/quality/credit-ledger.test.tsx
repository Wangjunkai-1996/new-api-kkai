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
import {
  createRootRoute,
  createRouter,
  createMemoryHistory,
  RouterProvider,
} from '@tanstack/react-router'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { useState } from 'react'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { cases } from '../../../../../docs/kkai/gpt-quality-guarantee/development/fixtures/receipt-journey.json'
import { CreditLedger, type LedgerFilter } from './credit-ledger'
import { useAmountsHidden } from './receipt-preferences'

vi.mock('./receipt-link', () => ({ ReceiptLink: () => null }))
vi.mock('./receipt-preferences', () => ({
  useAmountsHidden: vi.fn(() => false),
}))
vi.mock('./receipt-sheet', () => ({
  ChargeSheet: (props: { chargeId: string; onClose: () => void }) => (
    <button type='button' onClick={props.onClose}>
      {props.chargeId}
    </button>
  ),
}))

const clients: QueryClient[] = []
afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  vi.mocked(useAmountsHidden).mockReturnValue(false)
})

async function renderLedger(initial: LedgerFilter) {
  function Example() {
    const [filter, setFilter] = useState(initial)
    return <CreditLedger {...filter} onChange={setFilter} />
  }
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const router = createRouter({
    routeTree: createRootRoute({ component: Example }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

test('wallet lists only the posted allocation and opens its original charge without marking a notice read', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValue({ data: cases.split.by_destination.wallet })
  const put = vi
    .spyOn(api, 'put')
    .mockRejectedValue(new Error('Unexpected write'))
  await renderLedger({ destination: 'wallet', day: '2026-12-31' })
  const row = await screen.findByRole('button', {
    name: /Automatic GPT refund/,
  })
  expect(row).toHaveTextContent('+$0.06')
  expect(row).toHaveTextContent('Subscription')
  expect(row).toHaveTextContent('Wallet balance')
  expect(row).toHaveTextContent('Used on 2026-12-30')
  expect(get).toHaveBeenCalledWith(
    '/api/quality/self/credits',
    expect.objectContaining({
      params: {
        destination: 'wallet',
        delivery_day: '2026-12-31',
        p: 1,
        page_size: 20,
      },
    })
  )
  fireEvent.click(row)
  fireEvent.click(await screen.findByRole('button', { name: 'CHG-1230-S01' }))
  expect(row).toBeVisible()
  expect(get).toHaveBeenCalledOnce()
  expect(put).not.toHaveBeenCalled()
})

test('membership and subscription credits query separate destinations and reset the date without adding the full refund', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({ data: cases.paid.by_destination.membership })
    .mockResolvedValueOnce({ data: cases.split.by_destination.subscription })
    .mockResolvedValueOnce({ data: cases.transfer.by_destination.subscription })
    .mockResolvedValueOnce({ data: cases.split.by_destination.subscription })
  await renderLedger({ destination: 'membership', day: '2026-12-31' })
  expect(await screen.findByText('+$0.48')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Subscription' }))
  expect(await screen.findByText('+$0.18')).toBeVisible()
  expect(get.mock.calls[1][1]?.params).toMatchObject({
    destination: 'subscription',
    delivery_day: '2026-12-31',
    p: 1,
  })
  fireEvent.change(screen.getByLabelText('Credit date'), {
    target: { value: '2026-12-25' },
  })
  expect(await screen.findByText('No records')).toBeVisible()
  expect(get.mock.calls[2][1]?.params).toMatchObject({
    delivery_day: '2026-12-25',
    p: 1,
  })
  fireEvent.click(screen.getByRole('button', { name: 'Last 30 days' }))
  expect(await screen.findByText('+$0.18')).toBeVisible()
  expect(get.mock.calls[3][1]?.params).toEqual({
    destination: 'subscription',
    p: 1,
    page_size: 20,
  })
})

test('a transferred credit retains both endpoints and keeps the amount out of the accessible name when hidden', async () => {
  vi.mocked(useAmountsHidden).mockReturnValue(true)
  vi.spyOn(api, 'get').mockResolvedValue({
    data: cases.transfer.by_destination.wallet,
  })
  await renderLedger({ destination: 'wallet', day: '2026-12-25' })
  const rows = await screen.findAllByRole('button', {
    name: /Automatic GPT refund/,
  })
  expect(rows).toHaveLength(2)
  expect(rows[0]).toHaveAccessibleName(/Membership quota.*Wallet balance/)
  expect(document.body).not.toHaveTextContent('$0.08')
  expect(rows[0]).not.toHaveAccessibleName(/0\.08/)
})

test('a change to a later page refreshes page one instead of retaining a shifted cursor', async () => {
  const wallet = cases.paid.by_destination.wallet
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: { ...wallet, data: { ...wallet.data, page: 2, total: 22 } },
    })
    .mockResolvedValueOnce({
      data: {
        ...wallet,
        data: {
          ...wallet.data,
          page: 2,
          total: 21,
          items: wallet.data.items.slice(1),
        },
      },
    })
    .mockResolvedValueOnce({ data: wallet })
  await renderLedger({ destination: 'wallet', page: 2 })
  expect(await screen.findByText('Page 2 of 2')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(get).toHaveBeenCalledTimes(3))
  expect(get.mock.calls.map(([, options]) => options?.params)).toMatchObject([
    { p: 2 },
    { p: 2 },
    { p: 1 },
  ])
  expect(await screen.findByText('+$0.36')).toBeVisible()
})

test('rejects a response for another destination and can retry the same view', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: cases.paid.by_destination.membership })
    .mockResolvedValueOnce({ data: cases.paid.by_destination.wallet })
  await renderLedger({ destination: 'wallet' })
  expect(await screen.findByRole('alert')).toBeVisible()
  expect(screen.queryByText('+$0.48')).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('+$0.40')).toBeVisible()
})

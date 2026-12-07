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
  focusManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { AxiosError } from 'axios'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { getWalletUsageOverview } from '../api'
import { useWalletUsageOverview } from './use-wallet-usage-overview'

const identity = vi.hoisted(() => ({
  site: 'example.test',
  tenant: 0,
  user: 1,
  session: 'first',
}))
vi.mock('../api', () => ({ getWalletUsageOverview: vi.fn() }))
vi.mock('./use-wallet-payment-flow', () => ({
  useWalletPaymentIdentity: () => [
    identity.site,
    identity.tenant,
    identity.user,
    identity.session,
  ],
}))
vi.mock('@/lib/status-query', () => ({
  statusQueryOptions: {
    queryKey: ['status'],
    queryFn: () => ({}),
    staleTime: Infinity,
  },
}))

const snapshot = {
  as_of: 1_796_655_057,
  available_quota: 41_900_000,
  member_wallet_reserved_quota: 28_935_000,
  member_wallet_reserved_count: 59,
  member_wallet_settled_today_quota: 1_635_000,
  settlement_day: '2026-12-07',
  settlement_timezone: 'Asia/Shanghai' as const,
}
let client: QueryClient

function wrapper(props: { children: ReactNode }) {
  return (
    <QueryClientProvider client={client}>{props.children}</QueryClientProvider>
  )
}

beforeEach(() => {
  Object.assign(identity, {
    site: 'example.test',
    tenant: 0,
    user: 1,
    session: 'first',
  })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(['status'], {
    member_wallet_usage_overview_enabled: true,
  })
  vi.mocked(getWalletUsageOverview).mockResolvedValue(snapshot)
  focusManager.setFocused(true)
})

afterEach(() => {
  cleanup()
  client.clear()
  focusManager.setFocused(undefined)
  vi.useRealTimers()
  vi.resetAllMocks()
})

it('shares one query and hides cached amounts after a session or capability change', async () => {
  const first = renderHook(() => useWalletUsageOverview(true), { wrapper })
  const second = renderHook(() => useWalletUsageOverview(true), { wrapper })
  await waitFor(() => expect(second.result.current.snapshot).toEqual(snapshot))
  expect(getWalletUsageOverview).toHaveBeenCalledTimes(1)

  vi.mocked(getWalletUsageOverview).mockReturnValue(new Promise(() => {}))
  identity.session = 'second'
  first.rerender()
  expect(first.result.current.snapshot).toBeUndefined()
  expect(first.result.current.loading).toBe(true)

  act(() => client.setQueryData(['status'], {}))
  await waitFor(() => expect(first.result.current.enabled).toBe(false))
  expect(first.result.current.snapshot).toBeUndefined()
})

it('falls back to the legacy layout if a mixed backend returns 404', async () => {
  vi.mocked(getWalletUsageOverview).mockRejectedValueOnce(
    new AxiosError('missing', undefined, undefined, undefined, {
      status: 404,
    } as never)
  )
  const { result } = renderHook(() => useWalletUsageOverview(true), { wrapper })
  await waitFor(() => expect(result.current.enabled).toBe(false))
  expect(result.current.snapshot).toBeUndefined()
})

it('removes the last snapshot when the active session is denied', async () => {
  const { result } = renderHook(() => useWalletUsageOverview(true), { wrapper })
  await waitFor(() => expect(result.current.snapshot).toEqual(snapshot))
  vi.mocked(getWalletUsageOverview).mockRejectedValueOnce(
    new AxiosError('denied', undefined, undefined, undefined, {
      status: 403,
    } as never)
  )
  act(() => result.current.refresh())
  await waitFor(() => expect(result.current.snapshot).toBeUndefined())
  expect(result.current.error).toBeInstanceOf(AxiosError)
})

it('polls positive reservations in the foreground and stops after their release', async () => {
  vi.useFakeTimers()
  const { result } = renderHook(() => useWalletUsageOverview(true), { wrapper })
  await act(async () => vi.advanceTimersByTimeAsync(1))
  expect(result.current.snapshot).toEqual(snapshot)

  act(() => focusManager.setFocused(false))
  await act(async () => vi.advanceTimersByTimeAsync(30_000))
  expect(getWalletUsageOverview).toHaveBeenCalledTimes(1)

  act(() => focusManager.setFocused(true))
  await act(async () => vi.advanceTimersByTimeAsync(1))
  const callsAfterFocusing = vi.mocked(getWalletUsageOverview).mock.calls.length

  vi.mocked(getWalletUsageOverview).mockResolvedValueOnce({
    ...snapshot,
    member_wallet_reserved_count: 0,
    member_wallet_reserved_quota: 0,
  })
  await act(async () => vi.advanceTimersByTimeAsync(30_000))
  expect(getWalletUsageOverview).toHaveBeenCalledTimes(callsAfterFocusing + 1)
  expect(result.current.snapshot?.member_wallet_reserved_count).toBe(0)

  await act(async () => vi.advanceTimersByTimeAsync(30_000))
  expect(getWalletUsageOverview).toHaveBeenCalledTimes(callsAfterFocusing + 1)
})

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
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import journey from '../../../../../docs/kkai/gpt-quality-guarantee/development/fixtures/receipt-journey.json'
import { useReadNotice, useRefundNotifications } from './api'
import { receiptDate } from './format'
import { parseReceiptResponse, receiptRetryAt } from './receipt-response'
import {
  noticeSearch,
  qualitySearch,
  selectedNotice,
  overviewSchema,
} from './schema'

const { paid, split, supplement } = journey.cases
const notice = paid.overview.data.receipt
const client = new QueryClient({
  defaultOptions: { queries: { retry: false } },
})
const wrapper = ({ children }: { children: React.ReactNode }) => (
  <QueryClientProvider client={client}>{children}</QueryClientProvider>
)

function signIn(id: number) {
  useAuthStore.getState().auth.setBundle({
    user: { id, username: 'test', role: 1 },
    token_type: 'Bearer',
    access_token: 'test',
    access_expires_at: 9999999999,
    session: {
      sid: `test-${id}`,
      current: true,
      ip: '',
      user_agent: '',
      login_method: 'test',
      created_at: 1,
      last_active_at: 1,
      expires_at: 9999999999,
    },
  })
  return [location.host, id, 1, `test-${id}`].join('/')
}
afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

describe('receipt query contract', () => {
  test.each(Object.entries(journey.cases))(
    'checks data for %s',
    (_name, item) => {
      expect(parseReceiptResponse('overview', item.overview.data)).toEqual(
        item.overview.data
      )
      if ('credits' in item) {
        expect(
          parseReceiptResponse('credits', item.credits.data, item.credits_query)
        ).toEqual(item.credits.data)
      }
      if ('by_destination' in item) {
        for (const [destination, response] of Object.entries(
          item.by_destination
        )) {
          expect(
            parseReceiptResponse('credits', response.data, { destination })
          ).toEqual(response.data)
        }
      }
    }
  )

  test('rejects missing allocation, wrong scope and inconsistent amounts', () => {
    const partial = split.by_destination.wallet.data
    expect(() =>
      parseReceiptResponse('credits', partial, split.credits_query)
    ).toThrow()
    expect(() =>
      parseReceiptResponse('credits', partial, { destination: 'subscription' })
    ).toThrow()
    const page = structuredClone(paid.credits.data)
    page.items[0].credits[0].quota = '1'
    expect(() =>
      parseReceiptResponse('credits', page, paid.credits_query)
    ).toThrow()
    expect(() =>
      parseReceiptResponse('credits', paid.credits.data, {
        destination: 'wallet',
        delivery_day: '2026-12-30',
      })
    ).toThrow()
    for (const value of ['not-money', '01', '9223372036854775808', null, 1]) {
      const data = {
        ...paid.overview.data,
        receipt: { ...notice, credited_quota: value },
      }
      expect(overviewSchema.safeParse(data).success).toBe(false)
    }
  })

  test('supports Chinese locales, timezone boundaries and lossless revision links', () => {
    for (const locale of ['zhCN', 'zhTW']) {
      expect(receiptDate('2026-12-30', locale)).toContain('12月30日')
    }
    const revision = '9007199254740993'
    const query = noticeSearch({ ...notice, revision })
    expect(selectedNotice(qualitySearch.parse(query))).toEqual({
      id: notice.id,
      delivery_day: notice.delivery_day,
      revision,
    })
    for (const patch of [
      { quality: 'charges' },
      { quality_revision: 3 },
      { quality_revision: '0' },
      { quality_delivery_day: '2026-02-29' },
      { quality_notification_id: '../x' },
    ]) {
      expect(
        selectedNotice(qualitySearch.parse({ ...query, ...patch }))
      ).toBeUndefined()
    }
  })

  test('interprets server retry windows in seconds and HTTP dates', () => {
    function failure(header: string) {
      return {
        isAxiosError: true,
        response: { status: 429, headers: { 'retry-after': header } },
      }
    }
    expect(receiptRetryAt(failure('125'), 1000)).toBe(126000)
    expect(receiptRetryAt(failure('Thu, 01 Jan 1970 00:02:00 GMT'), 10)).toBe(
      120000
    )
    expect(receiptRetryAt(failure(''), 10)).toBe(60010)
  })

  test('an outdated confirmation never retries with the new revision', async () => {
    const id = signIn(42)
    const conflict = { isAxiosError: true, response: { status: 409 } }
    const put = vi.spyOn(api, 'put').mockRejectedValue(conflict)
    const invalidate = vi.spyOn(client, 'invalidateQueries')
    const hook = renderHook(() => useReadNotice(), { wrapper })
    await act(async () => {
      await expect(hook.result.current.mutateAsync(notice)).rejects.toBe(
        conflict
      )
    })
    expect(put).toHaveBeenCalledTimes(1)
    expect(put).toHaveBeenCalledWith(
      `${journey.api_prefix}notifications/${notice.id}/read`,
      { expected_revision: '3' },
      expect.anything()
    )
    expect(invalidate.mock.calls.map(([filter]) => filter?.queryKey)).toEqual([
      ['kkai', 'quality', id, 'notifications'],
      ['kkai', 'quality', id, 'overview'],
    ])
  })

  test('a session change cancels old reads, discards replay markers and ignores late data', async () => {
    const a = signIn(1)
    const key = ['kkai', 'quality-animation', a, 'paid/sample/3']
    client.setQueryData(key, true)
    let resolve!: (value: { data: typeof paid.notifications }) => void
    const delayed = new Promise<{ data: typeof paid.notifications }>((done) => {
      resolve = done
    })
    const get = vi
      .spyOn(api, 'get')
      .mockReturnValueOnce(delayed)
      .mockResolvedValue({ data: supplement.notifications })
    const { result } = renderHook(() => useRefundNotifications(true), {
      wrapper,
    })
    await waitFor(() => expect(get).toHaveBeenCalledOnce())
    expect(client.getQueryData(key)).toBe(true)
    act(() => {
      signIn(2)
    })
    await waitFor(() =>
      expect(result.current.data).toEqual(supplement.notifications.data)
    )
    expect(get.mock.calls[0][1]?.signal?.aborted).toBe(true)
    await act(async () => {
      resolve({ data: paid.notifications })
      await delayed
    })
    expect(client.getQueryData(key)).toBeUndefined()
    expect(
      client.getQueriesData({ queryKey: ['kkai', 'quality', a] })
    ).toHaveLength(0)
    expect(result.current.data).toEqual(supplement.notifications.data)
  })
})

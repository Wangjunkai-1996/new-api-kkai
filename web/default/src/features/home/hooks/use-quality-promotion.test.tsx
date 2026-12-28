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
import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, expect, test, vi } from 'vitest'

import { useQualityPromotion } from './use-quality-promotion'

const get = vi.hoisted(() => vi.fn())
vi.mock('@/lib/api', () => ({ api: { get } }))

afterEach(() => {
  get.mockReset()
  vi.restoreAllMocks()
})

function renderPromotion(path = '/assets/kikai-home.html') {
  const client = new QueryClient()
  const element = document.createElement('iframe')
  element.src = path
  const postMessage = vi.fn()
  Object.defineProperty(element, 'contentWindow', { value: { postMessage } })
  const frame = { current: element }
  const hook = renderHook(() => useQualityPromotion(frame, path), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  })
  return { ...hook, postMessage, client }
}

test('a restored homepage withdraws the promise when the previous backend lacks the feature', async () => {
  get
    .mockResolvedValueOnce({
      data: { success: true, data: { promotion_enabled: true } },
    })
    .mockRejectedValueOnce(new Error('404'))
  const { postMessage, client, result, unmount } = renderPromotion()
  const enabled = { type: 'kkai:quality', promotion_enabled: true }
  const hidden = { ...enabled, promotion_enabled: false }
  expect(postMessage).toHaveBeenNthCalledWith(1, hidden, '*')
  await waitFor(() =>
    expect(postMessage).toHaveBeenLastCalledWith(enabled, '*')
  )
  const onVerifiedLoad = result.current
  postMessage.mockClear()
  act(() => {
    window.dispatchEvent(
      new PageTransitionEvent('pageshow', { persisted: true })
    )
  })
  expect(postMessage).toHaveBeenNthCalledWith(1, hidden, '*')
  await waitFor(() => expect(client.isFetching()).toBe(0))
  await waitFor(() => expect(result.current).not.toBe(onVerifiedLoad))
  result.current()
  expect(postMessage).toHaveBeenLastCalledWith(hidden, '*')
  expect(postMessage).not.toHaveBeenCalledWith(enabled, '*')
  expect(get).toHaveBeenCalledTimes(2)
  unmount()
})

test('custom home content receives no platform guarantee messages', () => {
  const { postMessage, result, unmount } = renderPromotion(
    'https://example.invalid/assets/kikai-home.html'
  )
  result.current()
  expect(get).not.toHaveBeenCalled()
  expect(postMessage).not.toHaveBeenCalled()
  unmount()
})

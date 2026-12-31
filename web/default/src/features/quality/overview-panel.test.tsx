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
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import journey from '../../../../../docs/kkai/gpt-quality-guarantee/development/fixtures/receipt-journey.json'
import { OverviewActions } from './overview-actions'
import { OverviewPanel } from './overview-panel'

vi.mock('@/hooks/use-sidebar-config', () => ({
  useIsSidebarModuleVisible: () => false,
}))
vi.mock('@/features/requests/use-request-availability', () => ({
  useRequestAvailability: () => ({ available: false }),
}))

const { cases, api_prefix: prefix } = journey
let client: QueryClient
afterEach(() => {
  cleanup()
  client?.clear()
  vi.restoreAllMocks()
  vi.unstubAllEnvs()
})

async function mount(start: keyof typeof cases, statementState = 'credited') {
  let current = start
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, options) => {
    const item = cases[current]
    switch (url) {
      case `${prefix}overview`:
        return { data: item.overview }
      case `${prefix}notifications`:
        return { data: item.notifications }
      case `${prefix}credits`:
        if (
          (options?.params as { expected_revision?: string } | undefined)
            ?.expected_revision === '3'
        ) {
          return { data: cases.paid.credits }
        }
        if ('credits' in item) return { data: item.credits }
        break
      case `${prefix}charges`:
        if ('charges' in item) return { data: item.charges }
        break
      case `${prefix}statements/ST-20261230`:
        return {
          data: {
            success: true,
            data: {
              statement_id: 'ST-20261230',
              day: '2026-12-30',
              state: statementState,
              pending_quota: '0',
              credited_count: 3,
              refunded_quota: '620000',
              review_count: 0,
              revision: '3',
            },
          },
        }
    }
    throw new Error(`Unexpected overview query ${url}`)
  })
  const put = vi.spyOn(api, 'put').mockImplementation(async () => {
    current = 'acknowledged'
    return { data: { success: true, data: true } }
  })
  function Dashboard() {
    return (
      <>
        <OverviewActions onRules={vi.fn()} />
        <OverviewPanel logsVisible rulesOpen={false} onRulesChange={vi.fn()} />
      </>
    )
  }
  const router = createRouter({
    routeTree: createRootRoute({ component: Dashboard }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  const view = render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  async function refresh(next: keyof typeof cases) {
    current = next
    await act(async () => {
      await client.refetchQueries({
        predicate: ({ queryKey }) =>
          queryKey[3] === 'overview' || queryKey[3] === 'notifications',
      })
    })
  }
  return { ...view, refresh, get, put }
}

describe('overview interactions', () => {
  test('loads the guardian from the active frontend release on a credited receipt', async () => {
    vi.stubEnv('ASSET_PREFIX', '/frontend-releases/test/default/')
    const { container } = await mount('paid')
    await screen.findByText('GPT refund credited')
    expect(container.querySelector('.qo-art img')).toHaveAttribute(
      'src',
      '/frontend-releases/test/default/assets/kikai-guardian-v3.png'
    )
  })

  test('loads only the selected version on demand, hides amounts, and acknowledges only on explicit confirmation', async () => {
    const { container, get, put } = await mount('paid')
    const expand = await screen.findByRole('button', {
      name: 'View 3 requests',
    })
    expect(expand).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByRole('article')).toHaveAttribute('data-motion', 'static')
    expect(get.mock.calls.map(([url]) => url).sort()).toEqual([
      `${prefix}notifications`,
      `${prefix}overview`,
    ])
    expect(container.querySelector('.qo-headline')).toHaveTextContent('+$1.24')
    expect(container.querySelector('.qo-flow')).toHaveTextContent('+$0.76')
    expect(container.querySelector('.qo-flow')).toHaveTextContent('+$0.48')
    fireEvent.click(expand)
    await waitFor(() =>
      expect(container.querySelectorAll('button.qr-row')).toHaveLength(3)
    )
    expect(get).toHaveBeenCalledWith(
      `${prefix}credits`,
      expect.objectContaining({ params: cases.paid.credits_query })
    )
    fireEvent.click(screen.getByRole('button', { name: 'Hide refund amounts' }))
    expect(container.textContent).not.toContain('$')
    expect(container.innerHTML).not.toContain('1.24</')
    fireEvent.click(screen.getByRole('button', { name: 'Show refund amounts' }))
    fireEvent.click(screen.getByRole('button', { name: 'Collapse details' }))
    expect(put).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Got it!' }))
    const reopen = await screen.findByRole('button', { name: 'View receipt' })
    await waitFor(() => expect(reopen).toHaveFocus())
    expect(screen.getByText('3 requests refunded')).toBeVisible()
    expect(put).toHaveBeenCalledWith(
      `${prefix}notifications/NT-20261231/read`,
      { expected_revision: '3' },
      expect.anything()
    )
    fireEvent.click(reopen)
    await waitFor(() =>
      expect(container.querySelectorAll('button.qr-row')).toHaveLength(3)
    )
    expect(put).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('button', { name: 'Got it!' })).toBeNull()
  })
  test('keeps old detail rows stable until the user refreshes a supplement', async () => {
    const { refresh, container, put } = await mount('paid')
    fireEvent.click(
      await screen.findByRole('button', { name: 'View 3 requests' })
    )
    await waitFor(() =>
      expect(container.querySelectorAll('button.qr-row')).toHaveLength(3)
    )
    await refresh('supplement')
    expect(
      await screen.findByText('Refund details have changed.')
    ).toBeVisible()
    expect(container.querySelectorAll('button.qr-row')).toHaveLength(3)
    expect(screen.getByRole('button', { name: 'Got it!' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    fireEvent.click(
      await screen.findByRole('button', { name: 'View 4 requests' })
    )
    await waitFor(() =>
      expect(container.querySelectorAll('button.qr-row')).toHaveLength(4)
    )
    expect(put).not.toHaveBeenCalled()
  })
  test('requests the exact pending intersection and never promises a date during a pause', async () => {
    const { container, get, put } = await mount('paused')
    expect(await screen.findByText('Daily settlement is paused')).toBeVisible()
    expect(container.querySelector('.qo-headline')).not.toHaveTextContent('+')
    fireEvent.click(
      screen.getByRole('button', { name: 'View degradation period' })
    )
    await waitFor(() =>
      expect(container.querySelectorAll('button.qr-row')).toHaveLength(3)
    )
    expect(get).toHaveBeenCalledWith(
      `${prefix}charges`,
      expect.objectContaining({ params: cases.paused.charges_query })
    )
    expect(container).not.toHaveTextContent('12/31 01:00')
    expect(put).not.toHaveBeenCalled()
  })
  test.each(['credited', 'partial'])(
    'verifies the same statement before morphing the shield for %s',
    async (state) => {
      const match = window.matchMedia
      vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
        ...match(query),
        matches: false,
      }))
      const { container, refresh, get } = await mount('pending', state)
      await screen.findByText('Degradation confirmed, awaiting settlement')
      const shield = container.querySelector('.qo-art img')
      expect(shield).toHaveAttribute('src', '/assets/kikai-guardian-v3.png')
      await refresh('paid')
      await screen.findByText('GPT refund credited')
      expect(get).toHaveBeenCalledWith(
        `${prefix}statements/ST-20261230`,
        expect.anything()
      )
      const hero = screen.getByRole('article')
      if (state === 'credited') {
        expect(hero).toHaveAttribute('data-motion', 'settling')
        expect(container.querySelector('.qo-art img')).toBe(shield)
      } else {
        expect(hero).toHaveAttribute('data-motion', 'entry')
        expect(container.querySelector('.qo-art img')).not.toBe(shield)
      }
      const image = container.querySelector('.qo-art img')
      if (!image) throw new Error('Missing guardian image')
      fireEvent.error(image)
      expect(container.querySelector('.gg-mark')).toBeNull()
      expect(screen.getByRole('button', { name: 'Got it!' })).toBeEnabled()
    }
  )
})

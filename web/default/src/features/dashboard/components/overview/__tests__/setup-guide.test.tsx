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
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { LayoutProvider } from '@/context/layout-provider'
import type { TokenConnection } from '@/features/keys/api'
import {
  ApiKeysProvider,
  useApiKeys,
} from '@/features/keys/components/api-keys-provider'
import { HeaderWallet } from '@/features/wallet/components/header-wallet'
import { api } from '@/lib/api'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { formatQuota } from '@/lib/format'
import { useAuthStore } from '@/stores/auth-store'
import { useNotificationStore } from '@/stores/notification-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { OverviewDashboard } from '../overview-dashboard'

vi.mock('@/lib/copy-to-clipboard', () => ({ copyToClipboard: vi.fn() }))

const activeKey = {
  id: 1,
  name: 'App key',
  key: 'masked',
  status: 1,
  expired_time: -1,
  unlimited_quota: true,
  remain_quota: 0,
}
let tokens: (typeof activeKey & {
  group?: string
  model_limits_enabled?: boolean
  model_limits?: string
})[]
let tokenModels: Map<number, string[]>
let connection: TokenConnection | undefined
let pendingRequest: string | undefined

const storageKey = 'dashboard_overview_setup_guide_expanded'
let client: QueryClient
let keyLookupError: Error | null
let tenantId: number
let member: boolean
let enabled: boolean
let notices: boolean
const quote = {
  group_key: 'standard',
  display_name: 'Standard group',
  membership_ratio: 0.7,
  wallet_ratio: 1,
  coefficient: 0.7,
  savings: 0.3,
  enabled: true,
  published: true,
}
const tier = { id: 'gold', name: 'Gold plan', style: 'gold', enabled: true }

beforeEach(() => {
  window.localStorage.clear()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'dashboard-user',
    role: 1,
    quota: 1000000,
    used_quota: 1000,
    request_count: 1,
  })
  client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  keyLookupError = null
  tokens = [activeKey]
  tokenModels = new Map()
  connection = undefined
  pendingRequest = undefined
  vi.mocked(copyToClipboard).mockReset().mockResolvedValue(true)
  tenantId = 0
  member = false
  enabled = false
  notices = false
  useNotificationStore.setState({ readAnnouncementKeys: [] })
  vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === pendingRequest) {
      return new Promise<never>((_, reject) =>
        config?.signal?.addEventListener?.('abort', () =>
          reject(new Error('aborted'))
        )
      )
    }
    if (url === '/api/token/connection') {
      if (keyLookupError) throw keyLookupError
      return { data: { success: true, data: connection } }
    }
    if (url.startsWith('/api/token/?')) {
      if (keyLookupError) throw keyLookupError
      const query = new URL(url, 'https://example.test').searchParams
      const page = Number(query.get('p'))
      const page_size = Number(query.get('size'))
      const items = tokens.slice((page - 1) * page_size, page * page_size)
      return {
        data: {
          success: true,
          data: { items, total: tokens.length, page, page_size },
        },
      }
    }
    const match = url.match(/^\/api\/token\/(\d+)\/models$/)
    if (match) {
      const models = tokenModels.get(Number(match[1])) ?? [
        useAuthStore.getState().auth.user?.id === 2
          ? 'second-account-model'
          : 'gpt-4o-mini',
      ]
      return { data: { success: true, data: models } }
    }
    switch (url) {
      case '/api/site-config':
        return {
          data: {
            success: true,
            data: {
              tenant_id: tenantId,
              hostname: window.location.host,
              status: 'active',
              site_name: 'Test site',
            },
          },
        }
      case '/api/membership/catalog':
        return {
          data: {
            success: true,
            data: {
              runtime_enabled: enabled,
              sales_enabled: true,
              tiers: [tier],
              group_quotes: [{ ...quote, tier_quotes: { gold: quote } }],
            },
          },
        }
      case '/api/membership/self':
        return {
          data: {
            success: true,
            data: {
              server_time: 1800000000,
              account: member
                ? {
                    tier_id: 'gold',
                    status: 'active',
                    amount_total: 10000000,
                    amount_used: 3000000,
                    amount_reserved: 1000000,
                    expires_at: 1800864000,
                  }
                : null,
              tier: member ? tier : null,
              discounts: [
                quote,
                {
                  ...quote,
                  group_key: 'old',
                  display_name: 'Hidden group',
                  enabled: false,
                },
              ],
            },
          },
        }
      case '/api/invoices/policy':
        return { data: { success: true, data: { enabled: false } } }
      case '/api/status/groups':
        return { data: { success: true, data: { groups: [] } } }
      case '/api/requests/notifications':
        return { data: { success: true, data: { unread_count: 0, items: [] } } }
      case '/api/status':
        return {
          data: {
            data: {
              console_contract: {
                format_version: 1,
                api_contracts: [4],
                capabilities: connection ? ['token_connection'] : [],
              },
              api_info_enabled: false,
              announcements_enabled: notices,
              announcements: [
                {
                  id: 41,
                  content: 'Service alert',
                  type: 'warning',
                  extra: 'Maintenance soon',
                },
                {
                  id: 42,
                  content: 'Membership rates updated',
                  extra: 'New discount',
                },
              ],
              faq_enabled: false,
              uptime_kuma_enabled: false,
            },
          },
        }
      case '/api/data/self':
        return { data: { success: true, data: [] } }
      case '/api/data':
        return { data: { success: true, data: [] } }
      default:
        throw new Error(`Unexpected dashboard request: ${url}`)
    }
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  window.localStorage.clear()
})

async function renderOverview(withHeader = false) {
  const router = createRouter({
    routeTree: createRootRoute({
      component: withHeader
        ? () => (
            <LayoutProvider>
              <HeaderWallet />
              <OverviewDashboard />
            </LayoutProvider>
          )
        : OverviewDashboard,
    }),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  await router.load()
  return render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

describe('overview account and announcements', () => {
  it('subtracts reservations and masks amounts together with the header', async () => {
    member = true
    enabled = true
    const user = userEvent.setup()
    useAuthStore.getState().auth.setBootstrapState('complete')
    await renderOverview(true)
    expect(await screen.findByRole('meter')).toHaveAttribute(
      'aria-valuenow',
      '60'
    )
    expect(screen.getByText(formatQuota(6000000))).toBeVisible()
    expect(screen.getByText('Standard group')).toBeVisible()
    expect(screen.queryByText('Hidden group')).not.toBeInTheDocument()
    expect(
      screen.getByRole('link', { name: 'Membership orders' })
    ).toHaveAttribute('href', '/membership?view=orders')
    await user.click(screen.getByRole('button', { name: 'Hide amounts' }))
    expect(screen.queryByText(formatQuota(6000000))).not.toBeInTheDocument()
    expect(screen.queryByText(formatQuota(1000000))).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Wallet: Hide' })).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Show amounts' }))
    expect(screen.getByText(formatQuota(6000000))).toBeVisible()
  })
  it('previews published offers without presenting them as active membership and respects runtime shutdown', async () => {
    enabled = true
    useAuthStore.getState().auth.setBootstrapState('complete')
    await renderOverview()
    expect(
      await screen.findByText('Best available membership rates')
    ).toBeVisible()
    expect(screen.getByText('−30%')).toBeVisible()
    expect(screen.queryByRole('meter')).not.toBeInTheDocument()
    enabled = false
    await act(async () => {
      await client.invalidateQueries({ queryKey: ['membership'] })
    })
    await waitFor(() =>
      expect(
        screen.queryByText('Best available membership rates')
      ).not.toBeInTheDocument()
    )
  })
  it('pages through the pinned feed and shares read state with notifications', async () => {
    notices = true
    const user = userEvent.setup()
    await renderOverview()
    const banner = await screen.findByRole('region', { name: 'Announcements' })
    expect(within(banner).getByText('Service alert')).toBeVisible()
    await user.click(
      within(banner).getByRole('button', { name: 'Next announcement' })
    )
    await user.click(within(banner).getByText('Membership rates updated'))
    expect(await screen.findByRole('dialog')).toHaveTextContent('New discount')
    expect(useNotificationStore.getState().readAnnouncementKeys).toEqual([
      'id:42',
    ])
    await user.keyboard('{Escape}')
    await user.click(screen.getByRole('button', { name: 'Membership rates' }))
    expect(screen.queryByText('Service alert')).not.toBeInTheDocument()
    expect(screen.queryByText('Unread')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'All' }))
    expect(screen.getByText('Service alert')).toBeVisible()
    expect(screen.getByText('Unread')).toBeInTheDocument()
  })
})

describe('overview setup guide', () => {
  it('waits for auth bootstrap before the usage panel and resets its role-scoped filter state', async () => {
    const user = userEvent.setup()
    await renderOverview()

    expect(
      vi.mocked(api.get).mock.calls.some(([url]) => url === '/api/data')
    ).toBe(false)

    act(() => {
      useAuthStore.getState().auth.setBootstrapState('complete')
      useAuthStore.getState().auth.setUser({
        id: 1,
        username: 'admin-user',
        role: 10,
      })
    })

    await user.click(await screen.findByRole('button', { name: 'Filter' }))
    await user.type(screen.getByLabelText('Username'), 'alice')
    await user.click(screen.getByRole('button', { name: 'Apply Filters' }))
    expect(await screen.findByText(/alice/)).toBeVisible()
    expect(
      vi.mocked(api.get).mock.calls.some(([url]) => url === '/api/data')
    ).toBe(true)

    act(() => {
      useAuthStore.getState().auth.setUser({
        id: 1,
        username: 'regular-user',
        role: 1,
      })
    })

    await waitFor(() =>
      expect(screen.queryByText(/alice/)).not.toBeInTheDocument()
    )
    await user.click(await screen.findByRole('button', { name: 'Filter' }))
    expect(
      screen.queryByRole('textbox', { name: 'Username' })
    ).not.toBeInTheDocument()
    expect(
      vi.mocked(api.get).mock.calls.some(([url]) => url === '/api/data/self')
    ).toBe(true)

    act(() => {
      useAuthStore.getState().auth.setUser({
        id: 2,
        username: 'second-admin',
        role: 10,
      })
    })

    await user.click(await screen.findByRole('button', { name: 'Filter' }))
    expect(screen.getByRole('textbox', { name: 'Username' })).toHaveValue('')
  })

  it('fetches the new account key and models instead of reusing fresh data from the previous account', async () => {
    const user = userEvent.setup()
    await renderOverview()
    await user.click(await screen.findByRole('button', { name: 'Setup guide' }))
    expect(await screen.findByText('App key')).toBeVisible()
    tokens = [{ ...activeKey, name: 'Second account key' }]
    act(() => {
      useAuthStore.getState().auth.setUser({
        id: 2,
        username: 'second-user',
        role: 1,
        quota: 1000000,
        request_count: 1,
      })
    })
    expect(await screen.findByText('Second account key')).toBeVisible()
    await waitFor(() =>
      expect(screen.getByText(/-d '\{"model"/).textContent).toContain(
        'second-account-model'
      )
    )
    expect(screen.queryByText('App key')).not.toBeInTheDocument()
    expect(
      vi
        .mocked(api.get)
        .mock.calls.filter(([url]) => url.startsWith('/api/token/?'))
    ).toHaveLength(2)
    expect(
      vi
        .mocked(api.get)
        .mock.calls.filter(([url]) => url === '/api/token/1/models')
    ).toHaveLength(2)
  })

  it('refreshes the connection when returning after the last key is removed', async () => {
    const first = await renderOverview()
    expect(await screen.findByText('App key')).toBeVisible()
    first.unmount()

    const keys = renderHook(() => useApiKeys(), {
      wrapper: ({ children }) => (
        <QueryClientProvider client={client}>
          <ApiKeysProvider>{children}</ApiKeysProvider>
        </QueryClientProvider>
      ),
    })
    tokens = []
    act(() => keys.result.current.triggerRefresh())
    keys.unmount()

    await renderOverview()
    expect(await screen.findByText('No active API key')).toBeVisible()
    expect(screen.queryByText('App key')).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Copy cURL test' })
    ).toBeDisabled()
  })

  it('uses one preview request for 51 image-only keys and retains the completed guide', async () => {
    connection = { total: 51, preferred: { ...activeKey, name: 'Images' } }
    const post = vi.spyOn(api, 'post')
    await renderOverview()
    expect(await screen.findByText('Images')).toBeVisible()
    expect(screen.getByText('51 keys')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Setup guide' })).toHaveAttribute(
      'aria-expanded',
      'false'
    )
    expect(
      screen.getByRole('button', { name: 'Copy cURL test' })
    ).toBeDisabled()
    expect(
      vi
        .mocked(api.get)
        .mock.calls.map(([url]) => url)
        .filter((url) => url.startsWith('/api/token/'))
    ).toEqual(['/api/token/connection'])
    expect(post).not.toHaveBeenCalled()
  })

  it('revalidates the preview before revealing the key and stops on a model change', async () => {
    const user = userEvent.setup()
    connection = { total: 1, preferred: activeKey, model: 'chat-one' }
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { key: 'test-value' } },
    })
    await renderOverview()
    await screen.findByText('App key')
    const copy = screen.getByRole('button', { name: 'Copy cURL test' })
    expect(post).not.toHaveBeenCalled()
    connection = { ...connection, model: 'chat-two' }
    await user.click(copy)
    await waitFor(() => expect(copy).toBeEnabled())
    expect(post).not.toHaveBeenCalled()
    expect(copyToClipboard).not.toHaveBeenCalled()
    await user.click(copy)
    await waitFor(() =>
      expect(copyToClipboard).toHaveBeenCalledWith(
        expect.stringContaining('"model":"chat-two"')
      )
    )
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith('/api/token/1/key')
    expect(
      vi
        .mocked(api.get)
        .mock.calls.filter(([url]) => url === '/api/token/connection')
    ).toHaveLength(3)
    expect(document.body).not.toHaveTextContent('test-value')
  })

  it('keeps failed preview lookups retryable without silently falling back to the full scan', async () => {
    connection = { total: 1, preferred: activeKey, model: 'chat' }
    keyLookupError = new Error('Unavailable')
    const user = userEvent.setup()
    await renderOverview()
    const retry = await screen.findByRole('button', { name: 'Retry' })
    expect(
      screen.getByRole('button', { name: 'Copy cURL test' })
    ).toBeDisabled()
    expect(
      vi
        .mocked(api.get)
        .mock.calls.some(([url]) => url.startsWith('/api/token/?'))
    ).toBe(false)
    keyLookupError = null
    await user.click(retry)
    expect(await screen.findByText('App key')).toBeVisible()
  })

  it.each([
    '/api/token/connection',
    '/api/token/?p=1&size=50',
    '/api/token/1/models',
  ])('cancels the in-flight %s when leaving the overview', async (url) => {
    if (url === '/api/token/connection') connection = { total: 0 }
    pendingRequest = url
    const page = await renderOverview()
    await waitFor(() =>
      expect(api.get).toHaveBeenCalledWith(
        url,
        expect.objectContaining({
          signal: expect.any(AbortSignal),
          disableDuplicate: true,
        })
      )
    )
    const config = vi
      .mocked(api.get)
      .mock.calls.find(([path]) => path === url)?.[1]
    expect(config?.signal?.aborted).toBe(false)
    page.unmount()
    expect(config?.signal?.aborted).toBe(true)
  })

  it('finds a usable key beyond the first page and uses only models resolved for its group', async () => {
    const user = userEvent.setup()
    tokens = [
      ...Array.from({ length: 50 }, (_, i) => ({
        ...activeKey,
        id: 70 - i,
        status: 2,
      })),
      { ...activeKey, id: 20, expired_time: Math.floor(Date.now() / 1000) - 1 },
      { ...activeKey, id: 19, unlimited_quota: false },
      { ...activeKey, id: 18, group: 'empty' },
      {
        ...activeKey,
        id: 17,
        name: 'Routed key',
        group: 'custom',
        model_limits_enabled: true,
        model_limits: 'alias',
      },
    ]
    tokenModels.set(18, [])
    tokenModels.set(17, ['text-embedding-3-small', 'gpt-image-1', 'group-chat'])
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { key: 'test-value' } },
    })
    await renderOverview()
    expect(await screen.findByText('Routed key')).toBeVisible()
    expect(
      vi
        .mocked(api.get)
        .mock.calls.map(([url]) => url)
        .filter((url) => url.endsWith('/models'))
    ).toEqual(['/api/token/18/models', '/api/token/17/models'])
    expect(post).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Copy cURL test' }))
    await waitFor(() =>
      expect(copyToClipboard).toHaveBeenCalledWith(
        expect.stringContaining('"model":"group-chat"')
      )
    )
    expect(post).toHaveBeenCalledWith('/api/token/17/key')
    expect(document.body).not.toHaveTextContent('test-value')
  })

  it('does not fetch a secret if a previously usable key has been exhausted before copying', async () => {
    const user = userEvent.setup()
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValue(new Error('Unexpected key request'))
    tokens = [{ ...activeKey, unlimited_quota: false, remain_quota: 1 }]
    await renderOverview()
    await screen.findByText('App key')
    tokens = [{ ...activeKey, unlimited_quota: false, remain_quota: 0 }]
    await user.click(screen.getByRole('button', { name: 'Copy cURL test' }))
    expect(await screen.findByText('No active API key')).toBeVisible()
    expect(post).not.toHaveBeenCalled()
    expect(copyToClipboard).not.toHaveBeenCalled()
  })

  it('stops copy when permission changes would select a different key', async () => {
    const user = userEvent.setup()
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValue(new Error('Unexpected key request'))
    tokens = [{ ...activeKey, id: 2, name: 'Primary' }, activeKey]
    await renderOverview()
    await screen.findByText('Primary')
    tokenModels.set(2, [])
    await user.click(screen.getByRole('button', { name: 'Copy cURL test' }))
    expect(await screen.findByText('App key')).toBeVisible()
    expect(post).not.toHaveBeenCalled()
    expect(copyToClipboard).not.toHaveBeenCalled()
  })

  it('keeps the guide completed but disables copy when a valid key has no allowed models', async () => {
    tokenModels.set(1, [])
    await renderOverview()
    expect(
      await screen.findByRole('button', { name: 'Setup guide' })
    ).toBeVisible()
    expect(
      screen.getByRole('button', { name: 'Copy cURL test' })
    ).toBeDisabled()
    expect(
      vi.mocked(api.get).mock.calls.some(([url]) => url === '/api/user/models')
    ).toBe(false)
  })

  it('gives tenant customers a bounded generation sample without linking to the disabled Playground', async () => {
    tenantId = 12
    const user = userEvent.setup()
    await renderOverview()
    await user.click(await screen.findByRole('button', { name: 'Setup guide' }))
    const sample =
      screen.getByText(/-d '\{"model".*"messages"/).textContent ?? ''
    const body = JSON.parse(sample.trim().slice(4, -1))
    expect(body).toMatchObject({
      model: 'gpt-4o-mini',
      messages: [{ role: 'user', content: 'Say hello in one sentence.' }],
      max_tokens: 128,
    })
    expect(
      screen.getByRole('link', { name: /Send a request/ })
    ).toHaveAttribute('href', '/keys')
    expect(
      document.querySelector('a[href="/playground"]')
    ).not.toBeInTheDocument()
  })

  it('shows usage first and only a header entry when setup is complete', async () => {
    await renderOverview()

    const toggle = await screen.findByRole('button', { name: 'Setup guide' })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(
      screen.getAllByRole('heading').map((heading) => heading.textContent)
    ).toEqual(['Overview', 'Usage at a glance'])
    expect(screen.queryByText('Setup guide complete')).not.toBeInTheDocument()
    expect(screen.queryByText('Setup progress: 3/3')).not.toBeInTheDocument()
    for (const name of ['API Keys', 'Channels', 'Usage Logs', 'Pricing']) {
      expect(screen.queryByRole('button', { name })).not.toBeInTheDocument()
    }
    const panel = document.querySelector(
      `[id="${toggle.getAttribute('aria-controls') ?? ''}"]`
    )
    expect(panel).toBeInTheDocument()
    expect(panel).not.toBeVisible()
  })

  it('toggles the completed guide with the keyboard and restores focus after hiding it', async () => {
    const user = userEvent.setup()
    await renderOverview()
    const toggle = await screen.findByRole('button', { name: 'Setup guide' })

    await user.tab()
    expect(toggle).toHaveFocus()
    await user.keyboard('{Enter}')
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(
      document.querySelector(
        `[id="${toggle.getAttribute('aria-controls') ?? ''}"]`
      )
    ).toBeVisible()
    expect(
      screen.getByRole('heading', {
        name: 'Build on your API gateway in minutes',
      })
    ).toBeVisible()
    await waitFor(() =>
      expect(screen.getByRole('button', { name: /^API Keys/ })).toBeVisible()
    )

    await user.keyboard(' ')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveFocus()
    await user.click(toggle)
    await user.click(screen.getByRole('button', { name: 'Hide setup guide' }))
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveFocus()
  })

  it('restores the completed guide preference after remounting', async () => {
    const user = userEvent.setup()
    const first = await renderOverview()
    await user.click(await screen.findByRole('button', { name: 'Setup guide' }))
    first.unmount()

    const second = await renderOverview()
    expect(
      await screen.findByRole('button', { name: 'Setup guide' })
    ).toHaveAttribute('aria-expanded', 'true')
    await user.click(screen.getByRole('button', { name: 'Hide setup guide' }))
    second.unmount()

    await renderOverview()
    expect(
      await screen.findByRole('button', { name: 'Setup guide' })
    ).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('Setup guide complete')).not.toBeInTheDocument()
  })

  it('keeps the existing progress banner when an incomplete guide is manually collapsed', async () => {
    const user = userEvent.setup()
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'new-user', role: 1 })
    await renderOverview()

    await user.click(
      await screen.findByRole('button', { name: 'Hide setup guide' })
    )
    expect(screen.getByText('Setup progress: 1/3')).toBeVisible()
    expect(
      screen.getByText('Setup guide is collapsed. Expand it anytime.')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'API Keys' })).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Setup guide' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Show setup guide' }))
    expect(
      screen.getByRole('button', { name: 'Hide setup guide' })
    ).toBeVisible()
  })

  it('removes the collapsed progress banner when the remaining setup step completes', async () => {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'dashboard-user',
      role: 1,
      quota: 1000000,
    })
    window.localStorage.setItem(storageKey, 'collapsed')
    await renderOverview()
    expect(await screen.findByText('Setup progress: 2/3')).toBeVisible()

    act(() => {
      useAuthStore.getState().auth.setUser({
        id: 1,
        username: 'dashboard-user',
        role: 1,
        quota: 1000000,
        request_count: 1,
      })
    })
    expect(
      await screen.findByRole('button', { name: 'Setup guide' })
    ).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText(/Setup progress:/)).not.toBeInTheDocument()
  })

  it('does not show a completed setup entry when the key lookup fails', async () => {
    keyLookupError = new Error('Key lookup unavailable')
    await renderOverview()

    expect(
      await screen.findByRole('button', { name: 'Hide setup guide' })
    ).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Setup guide' })
    ).not.toBeInTheDocument()
  })
})

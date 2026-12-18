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
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { usageLogSchema } from '../../data/schema'
import { UsageLogsProvider, useUsageLogsContext } from '../usage-logs-provider'
import { UsageLogsTable } from '../usage-logs-table'

const site = vi.hoisted(() => ({ tenant_id: 0 }))
vi.mock('@/features/site-config', () => ({
  useSiteConfig: () => ({ data: site }),
}))

beforeEach(() => {
  site.tenant_id = 0
})

function LogsFixture() {
  const { viewScope, setViewScope } = useUsageLogsContext()
  return (
    <>
      <button
        type='button'
        onClick={() => setViewScope(viewScope === 'all' ? 'self' : 'all')}
      >
        Switch scope
      </button>
      <UsageLogsTable logCategory='common' />
    </>
  )
}

async function renderLogs(props: {
  role: number
  enabledPlans: boolean[]
  activeSubscription: boolean
  membershipResponse?: Promise<unknown>
  usageStats?: { quota: number; task_refunded_quota: number }
  logIps?: string[]
}) {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'tester', role: props.role })
  const records = ['wallet', 'subscription'].map((source, index) =>
    usageLogSchema.parse({
      id: index + 1,
      user_id: 1,
      created_at: 1788840000,
      type: 2,
      content: '',
      quota: 5000,
      ip: props.logIps?.[index],
      other: JSON.stringify({ billing_source: source }),
    })
  )
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = { quota: 0, rpm: 0, tpm: 0, ...props.usageStats }
    if (url === '/api/subscription/admin/plans') {
      data = props.enabledPlans.map((enabled) => ({ plan: { enabled } }))
    } else if (url === '/api/subscription/self') {
      data = {
        subscriptions: props.activeSubscription
          ? [{ subscription: { status: 'active' } }]
          : [],
        all_subscriptions: [{ subscription: { status: 'expired' } }],
      }
    } else if (url === '/api/membership/self') {
      data = props.membershipResponse
        ? await props.membershipResponse
        : { runtime_enabled: true, account: null, server_time: 1000 }
    } else if (
      url.startsWith('/api/log/?') ||
      url.startsWith('/api/log/self?')
    ) {
      data = { items: records, total: records.length }
    } else if (url === '/api/group/') {
      data = []
    } else if (url === '/api/user/self/groups') {
      data = {}
    }
    return { data: { success: true, data } }
  })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: LogsFixture,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({ initialEntries: ['/usage-logs/common'] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <UsageLogsProvider>
        <RouterProvider router={router} />
      </UsageLogsProvider>
    </QueryClientProvider>
  )
  await screen.findAllByText('$0.01')
  if (!props.membershipResponse) {
    await waitFor(() => expect(client.isFetching()).toBe(0))
  }
  return client
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  localStorage.clear()
})

test('excludes a fully refunded task from the usage total', async () => {
  await renderLogs({
    role: ROLE.USER,
    enabledPlans: [],
    activeSubscription: false,
    usageStats: { quota: 5250000, task_refunded_quota: 5250000 },
  })

  const label = screen.getByText('Usage after full task refunds')
  expect(label.parentElement).toHaveTextContent(/\$0(?:\.0+)?$/)
  expect(screen.queryByText('$10.5')).not.toBeInTheDocument()
})

test('keeps logs usable while membership is loading and then displays the membership summary', async () => {
  let resolveMembership: (value: unknown) => void = () => undefined
  const membershipResponse = new Promise<unknown>((resolve) => {
    resolveMembership = resolve
  })
  const client = await renderLogs({
    role: ROLE.USER,
    enabledPlans: [],
    activeSubscription: false,
    membershipResponse,
  })

  expect(screen.queryByText('Current membership')).not.toBeInTheDocument()
  expect(screen.getAllByText('$0.01')).toHaveLength(2)
  resolveMembership({
    runtime_enabled: true,
    account: { status: 'active', expires_at: 2000 },
    server_time: 1000,
    tier: { name: 'Gold' },
  })
  expect(await screen.findByText('Current membership')).toBeVisible()
  expect(screen.getByText('Gold')).toBeVisible()
  expect(screen.getByRole('link', { name: 'View membership' })).toHaveAttribute(
    'href',
    '/membership'
  )
  client.clear()
})

test.each([{ enabledPlans: [] }, { enabledPlans: [false] }])(
  'hides the wallet icon in admin view when no plan is enabled but keeps the subscription marker ($enabledPlans)',
  async ({ enabledPlans }) => {
    await renderLogs({
      role: ROLE.ADMIN,
      enabledPlans,
      activeSubscription: true,
    })

    expect(
      screen.queryByRole('img', { name: 'Wallet' })
    ).not.toBeInTheDocument()
    expect(screen.getByRole('img', { name: 'Subscription' })).toBeVisible()
  }
)

test('shows both source icons in admin view when any system plan is enabled', async () => {
  await renderLogs({
    role: ROLE.ADMIN,
    enabledPlans: [false, true],
    activeSubscription: false,
  })

  expect(screen.getByRole('img', { name: 'Wallet' })).toBeVisible()
  expect(screen.getByRole('img', { name: 'Subscription' })).toBeVisible()
})

test('keeps the subscription marker on a subscription-billed log for a user with only expired subscriptions', async () => {
  await renderLogs({
    role: ROLE.USER,
    enabledPlans: [true],
    activeSubscription: false,
  })

  expect(screen.queryByRole('img', { name: 'Wallet' })).not.toBeInTheDocument()
  expect(screen.getByRole('img', { name: 'Subscription' })).toBeVisible()
})

test('shows both source icons for a user with an active subscription', async () => {
  await renderLogs({
    role: ROLE.USER,
    enabledPlans: [],
    activeSubscription: true,
  })

  expect(screen.getByRole('img', { name: 'Wallet' })).toBeVisible()
  expect(screen.getByRole('img', { name: 'Subscription' })).toBeVisible()
})

test('uses personal subscriptions when an admin switches to only-self view', async () => {
  const user = userEvent.setup()
  const client = await renderLogs({
    role: ROLE.ADMIN,
    enabledPlans: [true],
    activeSubscription: false,
  })
  expect(screen.getByRole('img', { name: 'Wallet' })).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Switch scope' }))
  await waitFor(() => expect(client.isFetching()).toBe(0))
  expect(screen.queryByRole('img', { name: 'Wallet' })).not.toBeInTheDocument()
  expect(screen.getByRole('img', { name: 'Subscription' })).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Switch scope' }))
  expect(await screen.findByRole('img', { name: 'Wallet' })).toBeVisible()
})

test('loads reseller usage logs without requesting platform subscriptions', async () => {
  site.tenant_id = 42
  await renderLogs({
    role: ROLE.USER,
    enabledPlans: [true],
    activeSubscription: true,
  })

  expect(api.get).toHaveBeenCalledWith(
    expect.stringMatching(/^\/api\/log\/self\?/)
  )
  expect(
    vi
      .mocked(api.get)
      .mock.calls.some(([url]) => url.startsWith('/api/subscription/'))
  ).toBe(false)
  expect(screen.queryByRole('img', { name: 'Wallet' })).not.toBeInTheDocument()
})

test('shows client IPs by default and supports masking and toggling the column', async () => {
  const user = userEvent.setup()
  const ip = '2001:db8:85a3:8d3:1319:8a2e:370:7348'
  await renderLogs({
    role: ROLE.SUPER_ADMIN,
    enabledPlans: [],
    activeSubscription: false,
    logIps: [ip],
  })

  const table = screen.getByRole('table')
  expect(
    within(table).getByRole('columnheader', { name: /\bip\b/i })
  ).toBeVisible()
  expect(within(table).getByRole('cell', { name: ip })).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'Hide' }))
  expect(within(table).queryByText(ip)).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Show' }))
  expect(within(table).getByText(ip)).toBeVisible()

  await user.click(screen.getByRole('button', { name: 'View' }))
  const ipOption = screen.getByRole('menuitemcheckbox', { name: 'IP' })
  expect(ipOption).toBeChecked()
  await user.click(ipOption)
  expect(
    within(table).queryByRole('columnheader', { name: /\bip\b/i })
  ).not.toBeInTheDocument()
})

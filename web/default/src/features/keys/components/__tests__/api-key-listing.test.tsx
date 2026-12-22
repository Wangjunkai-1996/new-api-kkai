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
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import {
  act,
  cleanup,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { Toaster, toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { CUSTOM_GROUP } from '../../constants'
import { apiKeySchema, type ApiKey } from '../../types'
import { ApiKeyQuotaCell } from '../api-key-quota-cell'
import { useApiKeysColumns } from '../api-keys-columns'
import { ApiKeysDialogs } from '../api-keys-dialogs'
import { ApiKeysProvider } from '../api-keys-provider'
import { ApiKeysTable } from '../api-keys-table'

const now = 1_700_000_000_000
const key = apiKeySchema.parse({
  id: 7,
  name: 'production',
  key: 'demo********1234',
  status: 1,
  remain_quota: 40_000_000,
  used_quota: 60_000_000,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 0,
  accessed_time: 0,
  group: 'default',
  model_limits_enabled: false,
})
const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const clients: QueryClient[] = []

function QuotaTable(props: { apiKey: ApiKey }) {
  const columns = useApiKeysColumns(now).filter(
    (column) => column.id === 'quota'
  )
  // This test renders TanStack table cells directly; no compiler memoization is needed.
  // oxlint-disable-next-line react/incompatible-library
  const table = useReactTable({
    columns,
    data: [props.apiKey],
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <table>
      <thead>
        {table.getHeaderGroups().map((group) => (
          <tr key={group.id}>
            {group.headers.map((header) => (
              <th key={header.id}>
                {flexRender(
                  header.column.columnDef.header,
                  header.getContext()
                )}
              </th>
            ))}
          </tr>
        ))}
      </thead>
      <tbody>
        {table.getRowModel().rows.map((row) => (
          <tr key={row.id}>
            {row.getVisibleCells().map((cell) => (
              <td key={cell.id}>
                {flexRender(cell.column.columnDef.cell, cell.getContext())}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

function renderQuota(apiKey: ApiKey = key) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false } },
  })
  clients.push(client)
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <QuotaTable apiKey={apiKey} />
      </QueryClientProvider>
    </I18nextProvider>
  )
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: {} } })
})
afterEach(() => {
  cleanup()
  toast.dismiss()
  localStorage.clear()
  clients.splice(0).forEach((client) => client.clear())
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

it('shows remaining, percentage and used / total with the currency in the header', () => {
  renderQuota()
  expect(
    screen.getByRole('columnheader', { name: 'Quota ($)' })
  ).toBeInTheDocument()
  const trigger = screen.getByRole('button', {
    name: /Remaining 80; Remaining percentage 40%; Used amount 120/,
  })
  expect(within(trigger).getByText('40%')).toBeVisible()
  expect(within(trigger).getByText('Used 120 / 200')).toBeVisible()
  expect(within(trigger).getByText('80')).toHaveClass('text-left')
  expect(trigger.parentElement).toHaveClass('max-w-45')
  expect(trigger).not.toHaveTextContent('$')
  expect(trigger.querySelector('svg')).toBeNull()
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '40')
})

it.each([
  ['unused', 500000, 0, 100, 'text-emerald-500'],
  ['low remaining', 150000, 350000, 30, 'text-amber-500'],
  ['critical remaining', 50000, 450000, 10, 'text-rose-500'],
  ['exhausted', 0, 500000, 0, null],
  ['overdrawn', -50000, 500000, 0, null],
  ['zero total', 0, 0, 0, null],
  ['negative total', -500000, 100000, 0, null],
])(
  'renders the %s progress without invalid values or hiding negative balances',
  (_label, remaining, used, percentage, color) => {
    renderQuota({ ...key, remain_quota: remaining, used_quota: used })
    const button = screen.getByRole('button')
    const progress = screen.getByRole('progressbar')
    expect(progress).toHaveAttribute('aria-valuenow', String(percentage))
    if (color) expect(progress).toHaveClass(color)
    if (remaining < 0) {
      expect(
        within(button).getByText(remaining === -500000 ? '-1' : '-0.1')
      ).toHaveClass('text-destructive')
    }
  }
)

it('shows unlimited with cumulative usage and explains it on demand', async () => {
  renderQuota({ ...key, unlimited_quota: true })
  const button = screen.getByRole('button', { name: /Unlimited/ })
  expect(button).toHaveTextContent('Unlimited')
  expect(within(button).getByText('Used 120')).toBeVisible()
  expect(within(button).getByText('Unlimited Quota')).toHaveClass('text-left')
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  await userEvent.click(button)
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('120')).toBeInTheDocument()
  expect(detail).toHaveTextContent(
    'This API key has no quota limit. Requests still require available wallet or subscription quota.'
  )
})

it('keeps small custom-currency amounts exact and shows full values in the detail', async () => {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'CUSTOM',
      customCurrencySymbol: '🐱',
    },
  })
  renderQuota({ ...key, remain_quota: 1900, used_quota: 1100 })
  expect(
    screen.getByRole('columnheader', { name: 'Quota (🐱)' })
  ).toBeInTheDocument()
  const button = screen.getByRole('button')
  expect(button).toHaveTextContent('0.0038')
  expect(button).not.toHaveTextContent('🐱')
  await userEvent.click(button)
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('0.0022')).toBeInTheDocument()
  expect(within(detail).getByText('0.006')).toBeInTheDocument()
})

it.each([
  ['disabled', { status: 2 }],
  ['expired status', { status: 3 }],
  ['exhausted status', { status: 4 }],
  ['expired timestamp', { expired_time: now / 1000 - 1 }],
])('renders the %s progress bar in a neutral color', (_label, overrides) => {
  renderQuota({ ...key, ...overrides })
  expect(screen.getByRole('progressbar')).toHaveClass(
    'text-muted-foreground/60'
  )
})

it('recalculates the progress when remaining quota is edited', () => {
  const { rerender } = render(
    <I18nextProvider i18n={i18n}>
      <ApiKeyQuotaCell apiKey={key} now={now} />
    </I18nextProvider>
  )
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '40')
  rerender(
    <I18nextProvider i18n={i18n}>
      <ApiKeyQuotaCell
        apiKey={{ ...key, remain_quota: 90_000_000 }}
        now={now}
      />
    </I18nextProvider>
  )
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '60')
  expect(screen.getByText('180')).toBeInTheDocument()
})

it('opens details with the keyboard and restores focus when Escape closes them', async () => {
  renderQuota()
  const user = userEvent.setup()
  const button = screen.getByRole('button')
  act(() => button.focus())
  await user.keyboard('{Enter}')
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('80')).toBeInTheDocument()
  expect(within(detail).getByText('120')).toBeInTheDocument()
  expect(within(detail).getByText('200')).toBeInTheDocument()
  expect(within(detail).getByText('Remaining percentage')).toBeInTheDocument()
  expect(within(detail).getByText('40%')).toBeInTheDocument()
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(button).toHaveFocus()
})

it('keeps a long amount within its column while showing the full amount in details', async () => {
  renderQuota({ ...key, remain_quota: 123456789000000, used_quota: 0 })
  const button = screen.getByRole('button')
  expect(button).toHaveClass('w-full', 'min-w-0')
  expect(within(button).getByText('246,913,578')).toHaveClass('truncate')
  await userEvent.click(button)
  expect(
    within(await screen.findByRole('dialog')).getAllByText('246,913,578')
  ).toHaveLength(2)
})

function KeysPage() {
  return (
    <ApiKeysProvider>
      <ApiKeysTable />
      <ApiKeysDialogs />
      <Toaster />
    </ApiKeysProvider>
  )
}

async function renderKeysPage(
  status = 1,
  overrides: Partial<ApiKey> = {},
  systemStatus: Record<string, unknown> = {}
) {
  let currentKey = { ...key, status, ...overrides }
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url.startsWith('/api/token/')) {
      return {
        data: { success: true, data: { items: [currentKey], total: 1 } },
      }
    }
    return { data: { success: true, data: { default: { ratio: 1 } } } }
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { key: 'fake-key-for-test-only' } },
  })
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, data) => {
    const update = data as { id: number; status: number }
    currentKey = { ...currentKey, status: update.status }
    return { data: { success: true, data: currentKey } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(STATUS_QUERY_KEY, systemStatus)
  clients.push(client)
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const keysRoute = createRoute({
    getParentRoute: () => auth,
    path: 'keys/',
    component: KeysPage,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([keysRoute])]),
    history: createMemoryHistory({ initialEntries: ['/keys/'] }),
  })
  await router.load()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByText(currentKey.name)
  return { post, put, client }
}

it('searches all masked pages locally when the rollback server lacks POST search', async () => {
  const { post } = await renderKeysPage()
  const user = userEvent.setup()
  vi.mocked(api.get).mockImplementation(async (url) => ({
    data: {
      success: true,
      data: {
        page_size: 1,
        total: 2,
        items: [
          url.includes('p=2&')
            ? { ...key, id: 8, name: 'legacy-second', key: 'test****1234' }
            : { ...key, key: 'demo****5678' },
        ],
      },
    },
  }))
  await user.type(
    screen.getByRole('searchbox', { name: 'Search tokens, groups or models' }),
    'sk-test'
  )
  expect(await screen.findByText('legacy-second')).toBeVisible()
  expect(screen.queryByText(key.name)).toBeNull()
  expect(api.get).toHaveBeenCalledWith('/api/token/?p=2&size=100')
  expect(
    vi.mocked(api.get).mock.calls.some(([url]) => url.includes('sk-test'))
  ).toBe(false)
  expect(post).not.toHaveBeenCalled()
})

it('focuses search with slash and sends combined filters without putting the key in the URL', async () => {
  const { post } = await renderKeysPage(
    1,
    {},
    {
      console_contract: {
        format_version: 1,
        api_contracts: [4],
        capabilities: ['token_search_filters'],
      },
    }
  )
  const user = userEvent.setup()
  post.mockResolvedValue({
    data: { success: true, data: { items: [key], total: 1 } },
  })
  await user.keyboard('/')
  const search = screen.getByRole('searchbox', {
    name: 'Search tokens, groups or models',
  })
  expect(search).toHaveFocus()
  await user.type(search, 'sk-test')
  await user.click(screen.getByRole('button', { name: 'Multiple groups' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/token/search?p=1&size=20',
      expect.objectContaining({ q: 'sk-test', route: 'custom' })
    )
  )
})

it('updates selected tokens without resolving secrets', async () => {
  const { post, put } = await renderKeysPage()
  const user = userEvent.setup()
  await user.click(screen.getByRole('checkbox', { name: 'Select row' }))
  await user.click(screen.getByRole('button', { name: 'Batch disable' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/token/?status_only=true', {
      id: key.id,
      status: 2,
    })
  )
  expect(post).not.toHaveBeenCalled()
})

it.each([
  ['actions', /^Open menu$/, 'menu'],
  ['quota', /^Remaining 80;/, 'dialog'],
  ['models', /^Models:/, 'dialog'],
  ['IP restrictions', /^IP Restriction:/, 'dialog'],
] as const)('keeps %s open while the key expires', async (_, name, role) => {
  vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
  try {
    await renderKeysPage(1, {
      model_limits_enabled: true,
      model_limits: 'shared',
      allow_ips: '192.0.2.1',
      expired_time: Math.floor(Date.now() / 1000) + 10,
    })
    const progress = screen.getByRole('progressbar')
    expect(progress).toHaveClass('text-emerald-500')
    const trigger = screen.getByRole('button', { name })
    await userEvent.click(trigger)
    const panel = await screen.findByRole(role)
    act(() => vi.advanceTimersByTime(30_000))
    expect(trigger).toBeInTheDocument()
    expect(panel).toBeVisible()
    expect(progress).toHaveClass('text-muted-foreground/60')
  } finally {
    vi.useRealTimers()
  }
})

it('keeps the open group picker and its search when table timestamps refresh', async () => {
  vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
  try {
    const { client } = await renderKeysPage()
    act(() => {
      client.setQueryData(STATUS_QUERY_KEY, {
        console_contract: {
          format_version: 1,
          api_contracts: [4],
          capabilities: ['token_group_inline'],
        },
      })
    })
    const user = userEvent.setup()
    const picker = await screen.findByRole('combobox', {
      name: 'Group: production',
    })
    await user.click(picker)
    const search = screen.getByPlaceholderText('Search by provider or group')
    await user.type(search, 'default')
    act(() => vi.advanceTimersByTime(30_000))
    expect(picker).toBeInTheDocument()
    expect(picker).toHaveAttribute('aria-expanded', 'true')
    expect(search).toHaveFocus()
    expect(search).toHaveValue('default')
  } finally {
    vi.useRealTimers()
  }
})

it('groups identity, restrictions and dates into five data columns', async () => {
  await renderKeysPage(1, {
    model_limits_enabled: true,
    model_limits: 'shared',
    allow_ips: '192.0.2.1',
  })
  expect(screen.getAllByRole('columnheader')).toHaveLength(6)
  for (const name of [
    'Token and key',
    'Group',
    'Activity / expiry',
    'CC Switch and actions',
  ]) {
    expect(screen.getByRole('columnheader', { name })).toBeInTheDocument()
  }
  const identity = screen.getByRole('cell', { name: /production/ })
  expect(within(identity).getByText(/sk-demo/)).toBeVisible()
  expect(
    within(identity).getByRole('button', { name: /Models:/ })
  ).toBeVisible()
  expect(
    within(identity).getByRole('button', { name: /IP Restriction:/ })
  ).toBeVisible()
  const timeCell = screen.getByRole('cell', { name: /Created.*Last Used/ })
  expect(within(timeCell).getByText('Last Used')).toBeInTheDocument()
  expect(within(timeCell).getByText('Never expires')).toBeInTheDocument()
  const quotaHeader = screen.getByRole('columnheader', { name: 'Quota ($)' })
  const quotaTrigger = screen.getByRole('button', {
    name: /Remaining 80; Remaining percentage 40%; Used amount 120/,
  })
  expect(quotaHeader).not.toHaveClass('pr-8')
  expect(quotaTrigger.closest('td')).not.toHaveClass('pr-8')
})

it('restores dates hidden by the old default and preserves unrelated column preferences', async () => {
  localStorage.setItem(
    'api-keys:column-visibility',
    JSON.stringify({
      created_time: false,
      accessed_time: false,
      expired_time: false,
      model_limits: false,
    })
  )
  await renderKeysPage(1, {
    model_limits_enabled: true,
    model_limits: 'hidden',
  })
  expect(
    screen.getByRole('columnheader', { name: 'Activity / expiry' })
  ).toBeInTheDocument()
  expect(screen.getByText('Created')).toBeInTheDocument()
  expect(screen.getByText('Never expires')).toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: /Models:/ })
  ).not.toBeInTheDocument()
})

it.each([false, true])(
  'keeps CC Switch accessible when the group column is hidden, mobile=%s',
  async (mobile) => {
    const matchMedia = window.matchMedia
    vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
      ...matchMedia(query),
      matches: mobile && query.includes('max-width'),
    }))
    localStorage.setItem(
      'api-keys:column-visibility',
      JSON.stringify({ group: false })
    )
    const { post } = await renderKeysPage()
    const user = userEvent.setup()
    expect(
      screen.queryByRole('columnheader', { name: 'Group' })
    ).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(post).not.toHaveBeenCalled()
    if (mobile) {
      expect(
        screen.queryByRole('menuitem', { name: 'CC Switch' })
      ).not.toBeInTheDocument()
      await user.keyboard('{Escape}')
      await user.click(screen.getByRole('button', { name: 'CC Switch' }))
    } else {
      expect(
        screen.queryByRole('button', { name: 'CC Switch' })
      ).not.toBeInTheDocument()
      await user.click(screen.getByRole('menuitem', { name: 'CC Switch' }))
    }

    const dialog = await screen.findByRole('dialog', {
      name: /Import to CC Switch/,
    })
    expect(within(dialog).getByText('production')).toBeVisible()
    expect(post).toHaveBeenCalledExactlyOnceWith('/api/token/7/key')
  }
)

it.each([
  [1, 'Disable', 2, 'Disabled'],
  [2, 'Enable', 1, 'Enabled'],
])(
  'keeps status %s toggling at its original row button without fetching a full key',
  async (status, action, nextStatus, nextLabel) => {
    const { post, put } = await renderKeysPage(status)
    const user = userEvent.setup()
    const button = screen.getByRole('button', { name: action })
    act(() => button.focus())
    await user.keyboard('{Enter}')
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/token/?status_only=true', {
        id: 7,
        status: nextStatus,
      })
    )
    await within(screen.getByRole('table')).findByText(nextLabel)
    expect(post).not.toHaveBeenCalled()
  }
)

it('keeps expired status when the server refuses reactivation', async () => {
  const { put, post } = await renderKeysPage(3)
  put.mockResolvedValue({ data: { success: false, message: 'Token expired' } })
  await userEvent.click(screen.getByRole('button', { name: 'Enable' }))
  await screen.findByText('Token expired')
  expect(
    within(screen.getByRole('table')).getByText('Expired')
  ).toBeInTheDocument()
  expect(
    within(screen.getByRole('table')).queryByText('Enabled')
  ).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
})

it.each([true, false])(
  'fetches a full key only on explicit copy and honors permission success=%s',
  async (success) => {
    const user = userEvent.setup()
    const { post } = await renderKeysPage()
    post.mockResolvedValue(
      success
        ? { data: { success: true, data: { key: 'fake-key-for-test-only' } } }
        : { data: { success: false, message: 'Verification required' } }
    )
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(post).not.toHaveBeenCalled()
    await user.click(screen.getByRole('menuitem', { name: 'Copy Key' }))
    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/token/7/key'))
    if (success) {
      await waitFor(() =>
        expect(copy).toHaveBeenCalledWith('sk-fake-key-for-test-only')
      )
    } else {
      await screen.findByText('Verification required')
      expect(copy).not.toHaveBeenCalled()
    }
  }
)

it('opens an AstrLink link with fetched group models for an unlimited key', async () => {
  const user = userEvent.setup()
  const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
  const { post } = await renderKeysPage(
    1,
    {
      name: '测试gpt',
      group: 'gpt-ultrafast',
      model_limits_enabled: false,
      model_limits: '',
    },
    {
      system_name: 'New API',
      server_address: 'https://relay.example.com/',
    }
  )
  const getSpy = vi.mocked(api.get)
  const previousImpl = getSpy.getMockImplementation()
  getSpy.mockImplementation(async (url, config) => {
    if (url === '/api/user/models') {
      return {
        data: { success: true, data: ['gpt-5.4', 'gpt-5.4-mini'] },
      }
    }
    return previousImpl
      ? previousImpl(url, config)
      : { data: { success: true, data: {} } }
  })

  try {
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(post).not.toHaveBeenCalled()
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))

    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/token/7/key'))
    await waitFor(() => expect(openSpy).toHaveBeenCalledTimes(1))
    expect(getSpy).toHaveBeenCalledWith('/api/user/models', {
      params: { group: 'gpt-ultrafast' },
    })

    const [openedUrl, target, features] = openSpy.mock.calls[0]
    expect(target).toBe('_blank')
    expect(features).toBe('noopener')
    expect(String(openedUrl)).toMatch(/^astrlink:\/\/v1\/providers\/import\?/)
    const params = new URLSearchParams(
      String(openedUrl).slice('astrlink://v1/providers/import?'.length)
    )
    expect(params.get('kind')).toBe('newapi')
    expect(params.get('name')).toBe('New API - 测试gpt')
    expect(params.get('base_url')).toBe('https://relay.example.com')
    expect(params.get('api_key')).toBe('sk-fake-key-for-test-only')
    expect(params.get('models')).toBe('gpt-5.4,gpt-5.4-mini')
  } finally {
    openSpy.mockRestore()
  }
})

it('imports the effective token model list for a custom group', async () => {
  const user = userEvent.setup()
  const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
  await renderKeysPage(
    1,
    {
      group: CUSTOM_GROUP,
      auto_groups: ['vip', 'default'],
      model_limits_enabled: true,
      model_limits: 'shared,unavailable',
    },
    { server_address: 'https://relay.example.com' }
  )
  const getSpy = vi.mocked(api.get)
  const original = getSpy.getMockImplementation()
  getSpy.mockImplementation(async (url, config) => {
    if (url === '/api/token/7/models') {
      return { data: { success: true, data: ['shared'] } }
    }
    return original
      ? original(url, config)
      : { data: { success: true, data: {} } }
  })
  try {
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))
    await waitFor(() => expect(openSpy).toHaveBeenCalledTimes(1))
    expect(
      new URL(String(openSpy.mock.calls[0][0])).searchParams.get('models')
    ).toBe('shared')
    expect(getSpy).toHaveBeenCalledWith('/api/token/7/models')
  } finally {
    openSpy.mockRestore()
  }
})

it('uses explicit model limits for AstrLink without fetching user models', async () => {
  const user = userEvent.setup()
  const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
  const { post } = await renderKeysPage(
    1,
    {
      name: '限定模型',
      group: 'default',
      model_limits_enabled: true,
      model_limits: 'gpt-5.4,claude-sonnet-4-6',
    },
    {
      system_name: 'New API',
      server_address: 'https://relay.example.com/',
    }
  )
  const getSpy = vi.mocked(api.get)
  getSpy.mockClear()

  try {
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))

    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/token/7/key'))
    await waitFor(() => expect(openSpy).toHaveBeenCalledTimes(1))
    expect(getSpy).not.toHaveBeenCalledWith(
      '/api/user/models',
      expect.anything()
    )
    expect(getSpy).not.toHaveBeenCalledWith('/api/user/models')

    const params = new URLSearchParams(
      String(openSpy.mock.calls[0][0]).slice(
        'astrlink://v1/providers/import?'.length
      )
    )
    expect(params.get('models')).toBe('gpt-5.4,claude-sonnet-4-6')
  } finally {
    openSpy.mockRestore()
  }
})

it('merges models across custom auto_groups and still opens AstrLink if model lookup fails', async () => {
  const user = userEvent.setup()
  const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
  await renderKeysPage(
    1,
    {
      name: '自动分组',
      group: 'auto',
      auto_groups: ['vip', 'default'],
      model_limits_enabled: false,
    },
    {
      server_address: 'https://relay.example.com',
    }
  )
  const getSpy = vi.mocked(api.get)
  const previousImpl = getSpy.getMockImplementation()
  getSpy.mockImplementation(async (url, config) => {
    if (url === '/api/user/models') {
      const group = (config as { params?: { group?: string } } | undefined)
        ?.params?.group
      if (group === 'vip') {
        return { data: { success: true, data: ['claude-opus-4-6', 'gpt-5.4'] } }
      }
      if (group === 'default') {
        return { data: { success: true, data: ['gpt-5.4', 'deepseek-chat'] } }
      }
    }
    return previousImpl
      ? previousImpl(url, config)
      : { data: { success: true, data: {} } }
  })

  try {
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))

    await waitFor(() => expect(openSpy).toHaveBeenCalledTimes(1))
    const params = new URLSearchParams(
      String(openSpy.mock.calls[0][0]).slice(
        'astrlink://v1/providers/import?'.length
      )
    )
    expect(params.get('models')).toBe('claude-opus-4-6,gpt-5.4,deepseek-chat')

    // Degrade cleanly if model lookup rejects on a later click.
    openSpy.mockClear()
    getSpy.mockImplementation(async (url, config) => {
      if (url === '/api/user/models') {
        throw new Error('network error')
      }
      return previousImpl
        ? previousImpl(url, config)
        : { data: { success: true, data: {} } }
    })
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))
    await waitFor(() => expect(openSpy).toHaveBeenCalledTimes(1))
    const degradedParams = new URLSearchParams(
      String(openSpy.mock.calls[0][0]).slice(
        'astrlink://v1/providers/import?'.length
      )
    )
    expect(degradedParams.has('models')).toBe(false)
  } finally {
    openSpy.mockRestore()
  }
})

it('does not open AstrLink when resolving the API key fails', async () => {
  const user = userEvent.setup()
  const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
  const { post } = await renderKeysPage()
  post.mockResolvedValue({
    data: { success: false, message: 'Verification required' },
  })

  try {
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))

    await screen.findByText('Verification required')
    expect(openSpy).not.toHaveBeenCalled()
  } finally {
    openSpy.mockRestore()
  }
})

it('keeps full mobile information without group or quota section headings', async () => {
  const matchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches: query.includes('max-width'),
  }))
  i18n.addResourceBundle('zh', 'translation', zh.translation)
  await i18n.changeLanguage('zh')
  try {
    await renderKeysPage()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByText('额度 ($)')).not.toBeInTheDocument()
    expect(screen.getByText('($)')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /剩余 80;/ })).toBeInTheDocument()
    expect(screen.getByText('80')).toBeInTheDocument()
    expect(screen.getByText('120')).toBeInTheDocument()
    expect(screen.getByText(zh.translation['Created'])).toBeInTheDocument()
    expect(screen.getByText(zh.translation['Last Used'])).toBeInTheDocument()
    expect(screen.getByText(zh.translation['Expires'])).toBeInTheDocument()
    expect(
      screen.queryByText(zh.translation['Group'], { exact: true })
    ).not.toBeInTheDocument()
    expect(screen.getByText('default')).toBeInTheDocument()
    expect(await screen.findByText('1x')).toBeInTheDocument()
    expect(screen.queryByText(zh.translation['Models'])).toBeNull()
    expect(screen.queryByText(zh.translation['IP Restriction'])).toBeNull()
  } finally {
    await i18n.changeLanguage('en')
  }
})

it('keeps mobile quota readable and opens complete model and IP restrictions by tapping', async () => {
  const matchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches: query.includes('max-width'),
  }))
  await renderKeysPage(1, {
    name: 'production-with-a-long-key-name',
    used_quota: 2245080000,
    unlimited_quota: true,
    model_limits_enabled: true,
    model_limits: 'model-alpha,model-beta-with-a-long-name',
    allow_ips: '192.0.2.1\n2001:db8::1',
  })
  const quota = screen.getByRole('button', {
    name: /Unlimited; Used amount 4,490.16/,
  })
  expect(quota).toHaveTextContent('Remaining($)UnlimitedUsed amount4,490.16')
  expect(quota.parentElement).toHaveClass('w-full')
  expect(quota.parentElement).not.toHaveClass('max-w-45')
  expect(quota.querySelector('[data-slot="api-key-quota-values"]')).toHaveClass(
    'grid-cols-[auto_minmax(0,1fr)]'
  )
  expect(within(quota).getByText('Unlimited')).toHaveClass(
    'text-right',
    'text-sm',
    'font-normal'
  )
  expect(within(quota).getByText('4,490.16')).toHaveClass(
    'tabular-nums',
    'text-sm',
    'font-normal',
    'text-right'
  )
  await userEvent.click(screen.getByRole('button', { name: /Models: 2 model/ }))
  let details = await screen.findByRole('dialog')
  expect(within(details).getByText('model-alpha')).toBeVisible()
  expect(within(details).getByText('model-beta-with-a-long-name')).toBeVisible()
  await userEvent.keyboard('{Escape}')
  await userEvent.click(
    screen.getByRole('button', { name: /IP Restriction: 2 IP/ })
  )
  details = await screen.findByRole('dialog')
  expect(within(details).getByText('192.0.2.1')).toBeVisible()
  expect(within(details).getByText('2001:db8::1')).toBeVisible()
})

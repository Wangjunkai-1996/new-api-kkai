/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { CUSTOM_GROUP } from '../constants'
import type { ApiKey } from '../types'
import { ApiKeyGroupCell, ApiKeyGroupsProvider } from './api-key-group-cell'

vi.mock('@/features/site-config', () => ({
  useSiteConfig: () => ({ data: { tenant_id: contractState.tenantId } }),
}))

vi.mock('@/hooks/use-console-contract', () => ({
  useConsoleContract: () => ({
    contract: {
      capabilities: contractState.supportsInlineGroup
        ? ['token_group_inline', ...contractState.capabilities]
        : [],
    },
  }),
}))

const apiMocks = vi.hoisted(() => ({
  getUserGroups: vi.fn(),
  updateApiKeyGroup: vi.fn(),
  getTokenAutoGroups: vi.fn(),
}))

const contextMocks = vi.hoisted(() => ({
  setCurrentRow: vi.fn(),
  setGroupEdit: vi.fn(),
  setOpen: vi.fn(),
  setResolvedKey: vi.fn(),
  resolveRealKey: vi.fn(),
  loadingKeys: {} as Record<number, boolean>,
  triggerRefresh: vi.fn(),
}))

const toastMocks = vi.hoisted(() => ({
  success: vi.fn(),
  error: vi.fn(),
}))

const contractState = vi.hoisted(() => ({
  supportsInlineGroup: true,
  capabilities: [] as string[],
  tenantId: 0,
}))

vi.mock('@/lib/api', () => ({
  getUserGroups: apiMocks.getUserGroups,
}))

vi.mock('../api', () => ({
  updateApiKeyGroup: apiMocks.updateApiKeyGroup,
  getTokenAutoGroups: apiMocks.getTokenAutoGroups,
}))

vi.mock('./api-keys-provider', () => ({
  useApiKeys: () => contextMocks,
}))

vi.mock('sonner', () => ({ toast: toastMocks }))

const userGroups = {
  default: {
    display_name: 'Default',
    desc: 'Balanced general purpose access',
    ratio: 1,
  },
  premium: {
    display_name: 'claudecode–满血企业',
    desc: 'Faster models for priority requests',
    ratio: 2,
  },
  auto2: {
    display_name: 'Balanced route',
    desc: 'Automatically selects an available group',
    ratio: 'auto',
    is_auto: true,
  },
}

const apiKey: ApiKey = {
  id: 17,
  name: 'Primary key',
  key: 'sk-****',
  status: 1,
  remain_quota: 100,
  used_quota: 0,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 1,
  accessed_time: 1,
  group: 'default',
  cross_group_retry: false,
  model_limits_enabled: false,
  model_limits: '',
  allow_ips: '',
  allow_user_quota_query: false,
}

const queryClients: QueryClient[] = []

function renderCell(row: ApiKey = apiKey) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  queryClients.push(queryClient)

  return render(
    <QueryClientProvider client={queryClient}>
      <ApiKeyGroupsProvider enabled>
        <ApiKeyGroupCell apiKey={row} />
      </ApiKeyGroupsProvider>
    </QueryClientProvider>
  )
}

async function openGroupMenu(user: ReturnType<typeof userEvent.setup>) {
  const trigger = screen.getByRole('combobox', { name: 'Group: Primary key' })
  await waitFor(() => expect(trigger).not.toBeDisabled())
  await user.click(trigger)
  return trigger
}

describe('ApiKeyGroupCell', () => {
  beforeEach(() => {
    contextMocks.loadingKeys = {}
    contextMocks.resolveRealKey.mockResolvedValue('sk-real-key')
    apiMocks.getUserGroups.mockResolvedValue({
      success: true,
      data: userGroups,
    })
    apiMocks.updateApiKeyGroup.mockResolvedValue({
      success: true,
      data: apiKey,
    })
  })

  afterEach(() => {
    vi.clearAllMocks()
    contractState.supportsInlineGroup = true
    contractState.capabilities = []
    contractState.tenantId = 0
    for (const queryClient of queryClients) queryClient.clear()
    queryClients.length = 0
  })

  test.each([true, false])(
    'opens the editor without a PATCH on custom group transitions (exit: %s)',
    async (exit) => {
      contractState.capabilities = ['token_custom_group']
      apiMocks.getTokenAutoGroups.mockResolvedValue({
        success: true,
        data: {
          groups: ['default'],
          max_count: 5,
          models: { default: ['gpt-5'] },
        },
      })
      const row = exit
        ? { ...apiKey, group: CUSTOM_GROUP, auto_groups: ['premium'] }
        : apiKey
      const user = userEvent.setup()
      renderCell(row)
      await openGroupMenu(user)
      const button = exit
        ? await screen.findByRole('option', { name: /Default/ })
        : await screen.findByRole('button', { name: /Custom group/i })
      await user.click(button)
      expect(contextMocks.setGroupEdit).toHaveBeenCalledWith({
        id: 17,
        target: exit ? 'default' : CUSTOM_GROUP,
      })
      expect(contextMocks.setOpen).toHaveBeenCalledWith('update')
      expect(apiMocks.updateApiKeyGroup).not.toHaveBeenCalled()
      expect(contextMocks.resolveRealKey).not.toHaveBeenCalled()
    }
  )

  test('shows the saved route read-only when custom groups are unavailable', () => {
    renderCell({
      ...apiKey,
      group: CUSTOM_GROUP,
      auto_groups: ['premium', 'default'],
    })
    expect(screen.getByText('premium → default')).toBeVisible()
    expect(screen.getByText(/Custom group routing/)).toHaveTextContent(
      'Unavailable'
    )
    expect(screen.queryByText(CUSTOM_GROUP)).toBeNull()
    expect(screen.queryByRole('combobox')).toBeNull()
    expect(apiMocks.getTokenAutoGroups).not.toHaveBeenCalled()
  })

  test('skips the custom catalog on tenant sites', async () => {
    contractState.capabilities = ['token_custom_group']
    contractState.tenantId = 5
    renderCell()
    await openGroupMenu(userEvent.setup())
    expect(apiMocks.getTokenAutoGroups).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: /Custom group/i })).toBeNull()
  })

  test('does not issue a request when the current group is selected again', async () => {
    const user = userEvent.setup()
    renderCell()

    await openGroupMenu(user)
    await user.click(screen.getByRole('option', { name: /Default/ }))

    expect(apiMocks.updateApiKeyGroup).not.toHaveBeenCalled()
    expect(contextMocks.triggerRefresh).not.toHaveBeenCalled()
  })

  test('finds a group by provider in the inline picker and patches its canonical key', async () => {
    const user = userEvent.setup()
    renderCell()

    await openGroupMenu(user)
    await user.type(
      screen.getByPlaceholderText('Search by provider or group'),
      'Anthropic'
    )
    const family = screen.getByRole('group', { name: 'Claude' })
    expect(screen.getAllByRole('option')).toHaveLength(1)
    await user.click(
      within(family).getByRole('option', { name: /claudecode–满血企业/ })
    )

    await waitFor(() =>
      expect(apiMocks.updateApiKeyGroup).toHaveBeenCalledWith(17, 'premium')
    )
    await waitFor(() =>
      expect(contextMocks.triggerRefresh).toHaveBeenCalledTimes(1)
    )
    expect(apiMocks.updateApiKeyGroup).toHaveBeenCalledTimes(1)
  })

  test('locks the trigger while changing groups and recovers after a failed response', async () => {
    const user = userEvent.setup()
    let resolveUpdate: ((value: unknown) => void) | undefined
    apiMocks.updateApiKeyGroup.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveUpdate = resolve
        })
    )
    renderCell()

    const trigger = await openGroupMenu(user)
    await user.click(screen.getByRole('button', { name: 'Claude' }))
    await user.click(
      screen.getByRole('option', { name: /claudecode–满血企业/ })
    )

    await waitFor(() => expect(trigger).toBeDisabled())
    resolveUpdate?.({
      success: false,
      message: 'Group update rejected',
    })
    await waitFor(() => expect(trigger).not.toBeDisabled())
    expect(contextMocks.triggerRefresh).not.toHaveBeenCalled()
    expect(toastMocks.error).toHaveBeenCalledWith('Group update rejected')
    expect(trigger).toHaveTextContent('Default')
  })

  test('opens the full editor when the backend lacks inline group support', async () => {
    contractState.supportsInlineGroup = false
    const user = userEvent.setup()
    renderCell()

    const fallback = await screen.findByRole('button', {
      name: 'Group: Primary key',
    })
    await user.click(fallback)

    expect(contextMocks.setCurrentRow).toHaveBeenCalledWith(apiKey)
    expect(contextMocks.setOpen).toHaveBeenCalledWith('update')
    expect(apiMocks.updateApiKeyGroup).not.toHaveBeenCalled()
  })

  test('resolves the real key before opening CC Switch', async () => {
    const user = userEvent.setup()
    let resolveKey: ((value: string) => void) | undefined
    contextMocks.resolveRealKey.mockImplementationOnce(
      () =>
        new Promise<string>((resolve) => {
          resolveKey = resolve
        })
    )
    renderCell()

    await user.click(screen.getByRole('button', { name: 'CC Switch' }))

    expect(contextMocks.resolveRealKey).toHaveBeenCalledWith(apiKey.id)
    expect(contextMocks.setResolvedKey).not.toHaveBeenCalled()
    expect(contextMocks.setCurrentRow).not.toHaveBeenCalled()
    expect(contextMocks.setOpen).not.toHaveBeenCalled()

    resolveKey?.('sk-real-key')
    await waitFor(() =>
      expect(contextMocks.setOpen).toHaveBeenCalledWith('cc-switch')
    )
    expect(contextMocks.setResolvedKey).toHaveBeenCalledWith('sk-real-key')
    expect(contextMocks.setCurrentRow).toHaveBeenCalledWith(apiKey)
  })

  test('does not open CC Switch when resolving the real key fails', async () => {
    contextMocks.resolveRealKey.mockResolvedValueOnce(null)
    const user = userEvent.setup()
    renderCell()

    await user.click(screen.getByRole('button', { name: 'CC Switch' }))

    await waitFor(() =>
      expect(contextMocks.resolveRealKey).toHaveBeenCalledWith(apiKey.id)
    )
    expect(contextMocks.setResolvedKey).not.toHaveBeenCalled()
    expect(contextMocks.setCurrentRow).not.toHaveBeenCalled()
    expect(contextMocks.setOpen).not.toHaveBeenCalledWith('cc-switch')
  })

  test('disables CC Switch while the real key is loading', () => {
    contextMocks.loadingKeys[apiKey.id] = true
    renderCell()

    const button = screen.getByRole('button', { name: 'CC Switch' })
    expect(button).toBeDisabled()
    expect(button).toHaveAttribute('aria-busy', 'true')
  })
})

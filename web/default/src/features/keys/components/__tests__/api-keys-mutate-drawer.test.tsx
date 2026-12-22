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
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'

import { CUSTOM_GROUP } from '../../constants'
import { apiKeySchema, type ApiKey } from '../../types'

const contractState = vi.hoisted(() => ({
  capabilities: ['token_user_quota_query'],
}))

vi.mock('@/features/site-config', () => ({
  useSiteConfig: () => ({ data: { tenant_id: 0 } }),
}))
vi.mock('@/hooks/use-console-contract', () => ({
  useConsoleContract: () => ({
    contract: {
      format_version: 1,
      api_contracts: [2, 3],
      capabilities: contractState.capabilities,
    },
  }),
}))

const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { QueryClient, QueryClientProvider } =
  await import('@tanstack/react-query')
const { api } = await import('@/lib/api')
const { ApiKeysProvider } = await import('../api-keys-provider')
const { ApiKeysMutateDrawer } = await import('../api-keys-mutate-drawer')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

type ApiMethod = (url: string, data?: unknown) => Promise<{ data: unknown }>
type MockableApi = {
  get: ApiMethod
  post: ApiMethod
}
type RenderedDrawer = {
  queryClient: InstanceType<typeof QueryClient>
}

const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get
const originalPost = apiClient.post
let renderedDrawer: RenderedDrawer | null = null

const userGroups = {
  auto: { desc: 'Automatic routing', ratio: 'auto' },
  default: { desc: 'Standard access', ratio: 1 },
  vip: { desc: 'Priority access', ratio: 2 },
  'enterprise-fast': {
    display_name: 'GPT – 企业 Fast',
    desc: 'Priority GPT access',
    ratio: 0.25,
  },
}

function installApiFixtures(
  createdPayloads: Array<Record<string, unknown>>,
  currentRow?: ApiKey
) {
  apiClient.get = async (url, config) => {
    if (currentRow && url === `/api/token/${currentRow.id}`) {
      return { data: { success: true, data: currentRow } }
    }
    switch (url) {
      case '/api/status':
        return {
          data: { success: true, data: { default_use_auto_group: true } },
        }
      case '/api/user/models':
        return { data: { success: true, data: [] } }
      case '/api/user/self/groups':
        return { data: { success: true, data: userGroups } }
      case '/api/token/auto-groups':
        if (
          (config as { params?: { group?: string } })?.params?.group ===
          CUSTOM_GROUP
        ) {
          return {
            data: {
              success: true,
              data: {
                groups: ['vip', 'default'],
                max_count: 3,
                model_match_names: { shared: ['shared-*'] },
                models: {
                  default: ['shared', 'default-only'],
                  vip: ['shared', 'vip-only'],
                },
              },
            },
          }
        }
        return {
          data: {
            success: true,
            data: { groups: ['vip', 'default'], max_count: 3 },
          },
        }
      default:
        throw new Error(`Unexpected GET ${url}`)
    }
  }
  apiClient.post = async (url, data) => {
    expect(url).toBe('/api/token/')
    expect(data && typeof data === 'object').toBeTruthy()
    createdPayloads.push(data as Record<string, unknown>)
    return { data: { success: true, data: {} } }
  }
}

async function renderDrawer(
  currentRow?: ApiKey,
  target?: string,
  initialModel?: string
): Promise<void> {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(
    ['status'],
    { default_use_auto_group: true },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-models'],
    { success: true, data: [] },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-groups'],
    { success: true, data: userGroups },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['token-auto-groups'],
    {
      success: true,
      data: { groups: ['vip', 'default'], max_count: 3 },
    },
    { updatedAt: freshAt }
  )
  renderedDrawer = { queryClient }

  render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <ApiKeysProvider>
          <ApiKeysMutateDrawer
            open
            currentRow={currentRow}
            initialModel={initialModel}
            initialGroup={target}
            groupEdit={
              target && currentRow ? { id: currentRow.id, target } : undefined
            }
            onOpenChange={() => undefined}
          />
        </ApiKeysProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
  await waitFor(
    () => {
      const label = currentRow ? 'Save changes' : 'Create token'
      const confirmOrder = contractState.capabilities.includes(
        'token_partial_update'
      )
        ? 'Save order'
        : 'Done'
      const saveButton = findButton(
        target === CUSTOM_GROUP ? confirmOrder : label,
        false
      )
      expect(saveButton).toBeEnabled()
    },
    { timeout: 1500 }
  )
}

function findButton(text: string, required: true): HTMLButtonElement
function findButton(text: string, required: false): HTMLButtonElement | null
function findButton(text: string, required = true): HTMLButtonElement | null {
  const button = screen
    .queryAllByRole<HTMLButtonElement>('button')
    .find((candidate) => candidate.textContent?.includes(text))
  if (required && !button) {
    throw new Error(`Expected button containing "${text}"`)
  }
  return button ?? null
}

function getControlByLabel(labelText: 'Name' | 'Quantity'): HTMLInputElement
function getControlByLabel(labelText: 'Group'): HTMLButtonElement
function getControlByLabel(labelText: 'Auto group order'): HTMLElement
function getControlByLabel(labelText: string): HTMLElement {
  const label = [...document.querySelectorAll<HTMLLabelElement>('label')].find(
    (candidate) => candidate.textContent?.trim() === labelText
  )
  if (!label) {
    throw new Error(`Expected label "${labelText}"`)
  }

  const control =
    label.control ??
    label
      .closest('[data-slot="form-item"]')
      ?.querySelector<HTMLElement>(
        '[data-slot="form-control"], input, textarea, button[role="combobox"], [role="group"]'
      )
  if (!control) {
    throw new Error(`Expected control for label "${labelText}"`)
  }
  return control
}

function changeInput(input: HTMLInputElement, value: string): void {
  fireEvent.input(input, { target: { value } })
}

function selectComboboxOption(
  trigger: HTMLButtonElement,
  optionDescription: string
): void {
  fireEvent.click(trigger)
  const groupSearch = screen.queryByPlaceholderText(
    'Search by provider or group'
  )
  if (groupSearch instanceof HTMLInputElement) {
    changeInput(groupSearch, optionDescription)
  }
  const option = [...screen.getAllByRole('option')].find((candidate) =>
    candidate.textContent?.includes(optionDescription)
  )
  if (!option) {
    throw new Error(`Expected option containing "${optionDescription}"`)
  }
  fireEvent.click(option)
}

afterEach(() => {
  contractState.capabilities = ['token_user_quota_query']
  apiClient.get = originalGet
  apiClient.post = originalPost
  localStorage.clear()
  if (renderedDrawer) {
    renderedDrawer.queryClient.clear()
    renderedDrawer = null
  }
})

describe('custom group drafts', () => {
  const key = apiKeySchema.parse({
    id: 9,
    name: 'Aggregate',
    key: '',
    status: 1,
    group: CUSTOM_GROUP,
    auto_groups: ['vip', 'default'],
    cross_group_retry: false,
    unlimited_quota: true,
    remain_quota: 0,
    used_quota: 0,
    expired_time: -1,
    created_time: 1,
    accessed_time: 0,
    model_limits_enabled: true,
    model_limits: 'shared',
  })

  test('only commits selected members on save and defaults to automatic fallback', async () => {
    contractState.capabilities = ['token_custom_group']
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderDrawer()
    changeInput(getControlByLabel('Name'), 'Aggregate')
    fireEvent.click(getControlByLabel('Group'))
    fireEvent.click(
      await screen.findByRole('button', { name: 'Custom group routing' })
    )
    fireEvent.click(
      await screen.findByRole('option', { name: /Priority access/ })
    )
    fireEvent.click(screen.getByRole('option', { name: /Standard access/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    await screen.findByText('Shared model routes')
    expect(payloads).toHaveLength(0)
    fireEvent.click(findButton('Create token', true))
    await waitFor(() => expect(payloads).toHaveLength(1))
    expect(payloads[0]).toMatchObject({
      group: CUSTOM_GROUP,
      auto_groups: ['vip', 'default'],
      cross_group_retry: true,
    })
  })

  test('saves a list routing edit only after confirmation and simulates failure locally', async () => {
    contractState.capabilities = [
      'token_custom_group',
      'token_group_inline',
      'token_partial_update',
    ]
    const limited = { ...key, model_limits: 'shared,vip-only' }
    installApiFixtures([], limited)
    const patch = vi
      .spyOn(api, 'patch')
      .mockResolvedValue({ data: { success: true } })
    await renderDrawer(limited, CUSTOM_GROUP)
    const retry = screen.getByRole('switch', {
      name: 'Automatically switch to a backup on failure',
    })
    expect(retry).not.toBeChecked()
    fireEvent.click(retry)
    fireEvent.click(
      screen.getByRole('button', { name: 'Test group #1 failure' })
    )
    const route = screen.getByText('shared', {
      selector: 'strong',
    }).parentElement
    expect(route).toHaveTextContent('Switched to #2')
    expect(
      screen.getByText('vip-only', { selector: 'strong' }).parentElement
    ).toHaveTextContent('No backup')
    expect(route).toHaveTextContent('Standard access')
    expect(route).not.toHaveTextContent('Priority access')
    expect(patch).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'End test' }))
    fireEvent.click(
      screen.getByRole('button', { name: 'Move Standard access up' })
    )
    fireEvent.click(screen.getByRole('button', { name: 'Save order' }))
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith('/api/token/9', {
        auto_groups: ['default', 'vip'],
        cross_group_retry: true,
        group: CUSTOM_GROUP,
      })
    )
    patch.mockRestore()
  })

  test('switching to a single group does not send an old quota or unrelated fields', async () => {
    contractState.capabilities = ['token_custom_group', 'token_partial_update']
    const limited = { ...key, unlimited_quota: false, remain_quota: 5000000 }
    installApiFixtures([], limited)
    const patch = vi
      .spyOn(api, 'patch')
      .mockResolvedValue({ data: { success: true } })
    const put = vi.spyOn(api, 'put')
    await renderDrawer(limited, CUSTOM_GROUP)
    fireEvent.click(
      screen.getByRole('button', { name: 'Switch to a single group' })
    )
    fireEvent.click(screen.getByRole('option', { name: /Standard access/ }))
    expect(await screen.findByText(/Saving will clear/)).toBeVisible()
    expect(patch).not.toHaveBeenCalled()
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith('/api/token/9', {
        group: 'default',
        auto_groups: [],
        cross_group_retry: false,
        confirm_custom_group_exit: true,
      })
    )
    expect(put).not.toHaveBeenCalled()
    patch.mockRestore()
    put.mockRestore()
  })

  test('a failed partial edit never retries as a full update', async () => {
    contractState.capabilities = ['token_custom_group', 'token_partial_update']
    installApiFixtures([], key)
    const patch = vi
      .spyOn(api, 'patch')
      .mockResolvedValue({ data: { success: false, message: 'Unsupported' } })
    const put = vi.spyOn(api, 'put')
    await renderDrawer(key)
    changeInput(getControlByLabel('Name'), 'renamed')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith('/api/token/9', { name: 'renamed' })
    )
    await waitFor(() => expect(findButton('Save changes', true)).toBeEnabled())
    expect(put).not.toHaveBeenCalled()
    put.mockRestore()
    patch.mockRestore()
  })

  test('sends an intentional zero balance without rewriting other settings', async () => {
    contractState.capabilities = ['token_custom_group', 'token_partial_update']
    const limited = { ...key, unlimited_quota: false, remain_quota: 5000000 }
    installApiFixtures([], limited)
    const patch = vi
      .spyOn(api, 'patch')
      .mockResolvedValue({ data: { success: true } })
    await renderDrawer(limited)
    changeInput(
      screen.getByRole<HTMLInputElement>('spinbutton', { name: /Quota/ }),
      '0'
    )
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith('/api/token/9', { remain_quota: 0 })
    )
    patch.mockRestore()
  })

  test('keeps the legacy list order as a draft until the full edit is confirmed', async () => {
    contractState.capabilities = ['token_custom_group', 'token_group_inline']
    const limited = { ...key, unlimited_quota: false, remain_quota: 1234567 }
    installApiFixtures([], limited)
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const patch = vi.spyOn(api, 'patch')
    await renderDrawer(limited, CUSTOM_GROUP)
    fireEvent.click(
      screen.getByRole('button', { name: 'Move Standard access up' })
    )
    fireEvent.click(findButton('Done', true))
    expect(put).not.toHaveBeenCalled()
    fireEvent.click(await screen.findByRole('button', { name: 'Save changes' }))
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith(
        '/api/token/',
        expect.objectContaining({
          id: 9,
          auto_groups: ['default', 'vip'],
          remain_quota: 1234567,
          model_limits: 'shared',
          name: limited.name,
        })
      )
    )
    expect(patch).not.toHaveBeenCalled()
    put.mockRestore()
    patch.mockRestore()
  })

  test('checks the current balance before replacing a legacy token', async () => {
    contractState.capabilities = ['token_custom_group']
    const limited = { ...key, unlimited_quota: false, remain_quota: 5000000 }
    installApiFixtures([], limited)
    const put = vi.spyOn(api, 'put')
    await renderDrawer(limited, 'default')
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { ...limited, remain_quota: 123 } },
    })
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(get).toHaveBeenCalledWith('/api/token/9'))
    await waitFor(() => expect(findButton('Save changes', true)).toBeEnabled())
    expect(put).not.toHaveBeenCalled()
    get.mockRestore()
    put.mockRestore()
  })

  test('cancelling a replacement leaves the previous order and retry setting untouched', async () => {
    contractState.capabilities = ['token_custom_group']
    installApiFixtures([], key)
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    await renderDrawer(key)
    fireEvent.click(findButton('Add group', true))
    fireEvent.click(
      await screen.findByRole('option', { name: /Priority access/ })
    )
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    const save = await screen.findByRole('button', { name: 'Save changes' })
    expect(put).not.toHaveBeenCalled()
    fireEvent.click(save)
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(put.mock.calls[0][1]).toMatchObject({
      group: CUSTOM_GROUP,
      auto_groups: ['vip', 'default'],
      cross_group_retry: false,
    })
    put.mockRestore()
  })

  test('previews only models authorized by a server-provided alias', async () => {
    contractState.capabilities = ['token_custom_group']
    const keyed = { ...key, model_limits: 'shared-*' }
    installApiFixtures([], keyed)
    await renderDrawer(keyed)
    expect(screen.getByText('shared')).toBeVisible()
    expect(screen.queryByText('vip-only')).toBeNull()
    expect(screen.queryByText('default-only')).toBeNull()
    expect(screen.queryByText(/View all/)).toBeNull()
  })

  test('keeps disabled fallback, previews the first matching group and preserves model limits after reorder', async () => {
    contractState.capabilities = ['token_custom_group']
    installApiFixtures([], key)
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    await renderDrawer(key)
    const route = screen.getByText('shared', {
      selector: 'strong',
    }).parentElement
    expect(route).toHaveTextContent('Priority access')
    expect(route).not.toHaveTextContent('Standard access')
    expect(screen.queryByText('vip-only')).toBeNull()
    fireEvent.click(
      screen.getByRole('button', { name: 'Move Standard access up' })
    )
    expect(route).toHaveTextContent('Standard access')
    expect(route).not.toHaveTextContent('Priority access')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(put.mock.calls[0][1]).toMatchObject({
      group: CUSTOM_GROUP,
      auto_groups: ['default', 'vip'],
      cross_group_retry: false,
      model_limits: 'shared',
    })
    expect(put.mock.calls[0][1]).not.toHaveProperty('confirm_custom_group_exit')
    put.mockRestore()
  })
  test('requires saving the draft before confirming departure from a custom group', async () => {
    contractState.capabilities = ['token_custom_group']
    installApiFixtures([], key)
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    await renderDrawer(key, 'default')
    expect(screen.getByText(/Saving will clear/)).toBeVisible()
    expect(put).not.toHaveBeenCalled()
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(put.mock.calls[0][1]).toMatchObject({
      group: 'default',
      auto_groups: [],
      cross_group_retry: false,
      confirm_custom_group_exit: true,
    })
    put.mockRestore()
  })
})

describe('API key provider group selection', () => {
  test('preselects the pricing model and group without creating until confirmed', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderDrawer(undefined, 'vip', 'shared')
    expect(screen.getByText('shared')).toBeVisible()
    expect(payloads).toHaveLength(0)
    changeInput(getControlByLabel('Name'), 'model key')
    fireEvent.click(findButton('Create token', true))
    await waitFor(() => expect(payloads).toHaveLength(1))
    expect(payloads[0]).toMatchObject({
      group: 'vip',
      model_limits: 'shared',
      model_limits_enabled: true,
      cross_group_retry: false,
    })
  })
  test('creates a key with the selected group identifier when searching by provider', async () => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads)
    await renderDrawer()
    changeInput(getControlByLabel('Name'), 'team key')
    fireEvent.click(screen.getByRole('combobox', { name: 'Group' }))
    fireEvent.change(
      screen.getByPlaceholderText('Search by provider or group'),
      {
        target: { value: 'openai' },
      }
    )
    const family = screen.getByRole('group', { name: 'OpenAI' })
    fireEvent.click(
      within(family).getByRole('option', { name: /GPT – 企业 Fast/ })
    )
    fireEvent.click(findButton('Create token', true))

    await waitFor(() => expect(payloads).toHaveLength(1))
    expect(payloads[0]).toMatchObject({
      group: 'enterprise-fast',
      cross_group_retry: false,
    })
  })

  test.each([false, true])(
    'edits a key with a retired group (replace it: %s)',
    async (replaceGroup) => {
      const key = apiKeySchema.parse({
        id: 7,
        name: 'Existing key',
        key: '',
        status: 1,
        group: 'retired-profile',
        auto_groups: ['vip'],
        cross_group_retry: true,
        unlimited_quota: true,
        remain_quota: 0,
        used_quota: 0,
        expired_time: -1,
        created_time: 1,
        accessed_time: 0,
        model_limits_enabled: false,
      })
      installApiFixtures([], key)
      const put = vi
        .spyOn(api, 'put')
        .mockResolvedValue({ data: { success: true } })
      await renderDrawer(key)

      const trigger = screen.getByRole('combobox', { name: 'Group' })
      expect(trigger).toHaveTextContent('retired-profile')
      expect(trigger).toHaveTextContent('Unavailable')
      if (replaceGroup) {
        fireEvent.click(trigger)
        expect(
          screen.getByRole('option', { name: /retired-profile/ })
        ).toHaveAttribute('aria-disabled', 'true')
        const family = screen.getByRole('group', { name: 'OpenAI' })
        fireEvent.click(
          within(family).getByRole('option', { name: /GPT – 企业 Fast/ })
        )
      }
      changeInput(getControlByLabel('Name'), 'Renamed')
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
      const [url, payload] = put.mock.calls[0]
      expect(url).toBe('/api/token/')
      expect(payload).toMatchObject({
        id: key.id,
        name: 'Renamed',
        group: replaceGroup ? 'enterprise-fast' : key.group,
        cross_group_retry: !replaceGroup,
      })
      if (replaceGroup) expect(payload).toHaveProperty('auto_groups', [])
      else expect(payload).not.toHaveProperty('auto_groups')
    }
  )
})

describe('API keys mutate drawer Auto group integration', () => {
  test('inherits the root Auto order and sends an empty override for every batch-created key', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderDrawer()

    const groupTrigger = getControlByLabel('Group')
    fireEvent.click(
      screen.getByText('Auto group order', { selector: 'summary span' })
    )
    expect(groupTrigger.textContent?.includes('Automatic routing')).toBe(true)
    expect(
      document.body.textContent?.includes(
        'Using the default Auto order (2 groups)'
      )
    ).toBe(true)
    expect(
      [
        ...document.querySelectorAll('[data-slot="global-auto-order-name"]'),
      ].map((item) => item.textContent)
    ).toEqual(['Priority access', 'Standard access'])
    expect(findButton('Restore default Auto order', true).disabled).toBe(true)

    changeInput(getControlByLabel('Name'), 'batch')
    changeInput(getControlByLabel('Quantity'), '2')
    fireEvent.click(findButton('Create token', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(2))

    expect(createdPayloads.length).toBe(2)
    expect(createdPayloads[0]?.name).toBe('batch')
    for (const payload of createdPayloads) {
      expect(payload.group).toBe('auto')
      expect(payload.auto_groups).toEqual([])
      expect(payload.cross_group_retry).toBe(true)
    }
  })

  test('restores the selected profile default order after changing groups', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderDrawer()

    fireEvent.click(
      screen.getByText('Auto group order', { selector: 'summary span' })
    )
    const autoOrderControl = getControlByLabel('Auto group order')
    const addGroupTrigger = autoOrderControl.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    if (!addGroupTrigger) {
      throw new Error('Expected Auto group order combobox')
    }
    selectComboboxOption(addGroupTrigger, 'Priority access')

    expect(
      document.querySelector('button[aria-label="Remove Priority access"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 groups selected')).toBe(
      true
    )
    expect(findButton('Restore default Auto order', true).disabled).toBe(false)

    const groupTrigger = getControlByLabel('Group')
    selectComboboxOption(groupTrigger, 'Standard access')
    expect(
      document.querySelector('button[aria-label="Remove Priority access"]')
    ).toBe(null)
    selectComboboxOption(groupTrigger, 'Automatic routing')
    fireEvent.click(
      screen.getByText('Auto group order', { selector: 'summary span' })
    )

    expect(
      document.querySelector('button[aria-label="Remove Priority access"]')
    ).toBeNull()
    expect(
      screen.getByText('Using the default Auto order (2 groups)')
    ).toBeVisible()
    expect(findButton('Restore default Auto order', true)).toBeDisabled()

    changeInput(getControlByLabel('Name'), 'custom')
    fireEvent.click(findButton('Create token', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.auto_groups).toEqual([])
  })
})

describe('API key expiry across editing sessions', () => {
  test.each(['close', 'save'] as const)(
    'keeps an uncached key non-expiring after %s of a key with an expiry',
    async (finish) => {
      installApiFixtures([])
      const first: ApiKey = {
        id: 1,
        name: 'expiring',
        key: '',
        status: 1,
        remain_quota: 0,
        used_quota: 0,
        unlimited_quota: true,
        expired_time: 2000000000,
        created_time: 1,
        accessed_time: 0,
        group: 'default',
        auto_groups: [],
        cross_group_retry: false,
        model_limits_enabled: false,
        model_limits: '',
        allow_ips: '',
        allow_user_quota_query: true,
      }
      const second = { ...first, id: 2, name: 'non-expiring', expired_time: -1 }
      let resolveDetail!: (value: { data: unknown }) => void
      const detail = new Promise<{ data: unknown }>((resolve) => {
        resolveDetail = resolve
      })
      const getFixture = apiClient.get
      const get = vi.spyOn(apiClient, 'get').mockImplementation((url) => {
        if (url === '/api/token/1') {
          return Promise.resolve({ data: { success: true, data: first } })
        }
        if (url === '/api/token/2') return detail
        return getFixture(url)
      })
      const put = vi
        .spyOn(api, 'put')
        .mockResolvedValue({ data: { success: true } })
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      })
      renderedDrawer = { queryClient }
      const close = vi.fn()
      const tree = (currentRow: ApiKey, open: boolean) => (
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <ApiKeysProvider>
              <ApiKeysMutateDrawer
                open={open}
                currentRow={currentRow}
                onOpenChange={close}
              />
            </ApiKeysProvider>
          </I18nextProvider>
        </QueryClientProvider>
      )
      const view = render(tree(first, true))
      await waitFor(() =>
        expect(findButton('Save changes', true)).toBeEnabled()
      )
      await waitFor(() => expect(screen.getByLabelText('Time')).toBeEnabled())

      if (finish === 'save') {
        fireEvent.click(findButton('Save changes', true))
        await waitFor(() => expect(put).toHaveBeenCalled())
        expect(put.mock.calls[0][1]).toMatchObject({
          id: 1,
          expired_time: 2000000000,
        })
      } else {
        fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0])
      }
      await waitFor(() => expect(close.mock.calls[0]?.[0]).toBe(false))
      view.rerender(tree(first, false))
      await waitFor(() =>
        expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      )
      view.rerender(tree(second, true))
      await waitFor(() => expect(get).toHaveBeenCalledWith('/api/token/2'))
      expect(findButton('Save changes', true)).toBeDisabled()
      await act(async () =>
        resolveDetail({ data: { success: true, data: second } })
      )
      await waitFor(() =>
        expect(findButton('Save changes', true)).toBeEnabled()
      )
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() =>
        expect(put).toHaveBeenLastCalledWith(
          '/api/token/',
          expect.objectContaining({ id: 2, expired_time: -1 })
        )
      )
    }
  )

  test.each(['Never', 'Clear'])(
    'submits a non-expiring key when its date is cleared with %s',
    async (action) => {
      const payloads: Array<Record<string, unknown>> = []
      installApiFixtures(payloads)
      await renderDrawer()
      changeInput(getControlByLabel('Name'), 'no-expiry')
      fireEvent.click(screen.getByRole('button', { name: '1 Month' }))
      expect(screen.getByLabelText('Time')).toBeEnabled()
      fireEvent.click(screen.getByRole('button', { name: action }))
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      fireEvent.click(findButton('Create token', true))
      await waitFor(() => expect(payloads).toHaveLength(1))
      expect(payloads[0]?.expired_time).toBe(-1)
    }
  )
})

describe('API keys mutate drawer user quota query switch', () => {
  test('sends false for a new key after the switch, which starts on, is turned off', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderDrawer()

    fireEvent.click(findButton('Advanced Settings', true))
    const quotaQuerySwitch = await screen.findByRole('switch', {
      name: 'Allow querying user quota',
    })
    expect(quotaQuerySwitch).toBeChecked()
    fireEvent.click(quotaQuerySwitch)
    expect(quotaQuerySwitch).not.toBeChecked()

    changeInput(getControlByLabel('Name'), 'no-user-quota')
    fireEvent.click(findButton('Create token', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.allow_user_quota_query).toBe(false)
  })
})

test('omits the quota permission when creating a key on the rollback backend', async () => {
  contractState.capabilities = []
  const payloads: Array<Record<string, unknown>> = []
  installApiFixtures(payloads)
  await renderDrawer()
  fireEvent.click(findButton('Advanced Settings', true))
  expect(
    screen.queryByRole('switch', { name: 'Allow querying user quota' })
  ).toBeNull()
  changeInput(getControlByLabel('Name'), 'compatible-key')
  fireEvent.click(findButton('Create token', true))
  await waitFor(() => expect(payloads).toHaveLength(1))
  expect(payloads[0]).not.toHaveProperty('allow_user_quota_query')
})

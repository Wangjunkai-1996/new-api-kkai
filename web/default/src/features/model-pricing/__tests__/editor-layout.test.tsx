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
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { afterEach, expect, it, vi } from 'vitest'

import { SettingsPageProvider } from '@/features/system-settings/components/settings-page-context'
import { ModelPricingEditorPanel } from '@/features/system-settings/models/model-pricing-sheet'
import { ModelRatioForm } from '@/features/system-settings/models/model-ratio-form'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import { usePricingPreferencesStore } from '@/stores/pricing-preferences-store'

import { ModelPricingPanel } from '../model-pricing-panel'
import type { PricingValues } from '../pricing'

const clients: QueryClient[] = []
const originalColumnVisibility = localStorage.getItem(
  'model-ratio-column-visibility'
)

afterEach(() => {
  cleanup()
  for (const client of clients) client.clear()
  clients.length = 0
  useAuthStore.getState().auth.setUser(null)
  if (originalColumnVisibility === null) {
    localStorage.removeItem('model-ratio-column-visibility')
  } else {
    localStorage.setItem(
      'model-ratio-column-visibility',
      originalColumnVisibility
    )
  }
})

it.each(['none', 'standard', 'claude_ttl', 'openai_ttl'] as const)(
  'uses the %s cache profile consistently in current billing and draft previews',
  async (mode) => {
    const cacheWriteMode = mode
    const effective = {
      ModelRatio: 2,
      CompletionRatio: 4,
      CacheRatio: 1,
      CreateCacheRatio: 1.25,
      ImageRatio: 1,
    }
    const configured = {}
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'administrator', role: 100 })
    usePricingPreferencesStore.setState({ currency: 'USD' })
    vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data: {
        success: true,
        data:
          url === '/api/option/model_pricing'
            ? {
                entries: [
                  {
                    model_name: 'gpt-4o-custom',
                    version: 'v1',
                    configured,
                    effective,
                    cache_write_mode: cacheWriteMode,
                  },
                ],
              }
            : [],
        vendors: [],
      },
    }))
    vi.spyOn(api, 'post').mockResolvedValue({
      data: {
        success: true,
        data: { effective, cache_write_mode: cacheWriteMode },
      },
    })
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    clients.push(client)
    render(
      <QueryClientProvider client={client}>
        <ModelPricingPanel modelName='gpt-4o-custom' />
      </QueryClientProvider>
    )
    const billing = await screen.findByRole('region', {
      name: 'Current Billing',
    })
    expect(within(billing).getByText('16')).toBeVisible()
    expect(within(billing).queryByText('Image input')).not.toBeInTheDocument()
    const preview = screen.getByRole('complementary', { name: 'Preview' })
    expect(await within(preview).findByText('$16')).toBeVisible()
    expect(
      within(preview).queryByText('Image input price')
    ).not.toBeInTheDocument()
    expect(
      within(preview).queryByText('Cache read price')
    ).not.toBeInTheDocument()
    expect(
      within(billing).queryByText('Cache read price')
    ).not.toBeInTheDocument()
    for (const panel of [billing, preview]) {
      if (mode === 'none') {
        expect(
          within(panel).queryByText('Standard cache write price')
        ).not.toBeInTheDocument()
        expect(
          within(panel).queryByText('Cache create (1h) price')
        ).not.toBeInTheDocument()
        expect(
          within(panel).queryByText('Cache create (12h) price')
        ).not.toBeInTheDocument()
      } else {
        let writeLabel = 'Standard cache write price'
        if (mode === 'claude_ttl') writeLabel = 'Cache create (5m) price'
        if (mode === 'openai_ttl') writeLabel = 'Cache create (30m) price'
        expect(
          within(panel).getByText(writeLabel).nextElementSibling
        ).toHaveTextContent('$5')
        if (mode === 'claude_ttl') {
          expect(
            within(panel).getByText('Cache create (1h) price')
              .nextElementSibling
          ).toHaveTextContent('$8')
        } else {
          expect(
            within(panel).queryByText('Cache create (1h) price')
          ).not.toBeInTheDocument()
        }
        if (mode === 'openai_ttl') {
          expect(
            within(panel).getByText('Cache create (12h) price')
              .nextElementSibling
          ).toHaveTextContent('$10')
        } else {
          expect(
            within(panel).queryByText('Cache create (12h) price')
          ).not.toBeInTheDocument()
        }
      }
    }
    expect(
      screen.getByRole('textbox', { name: 'Completion price' })
    ).toHaveValue('16')
    expect(
      screen.getByRole('textbox', { name: 'Cache read price' })
    ).toHaveValue('4')
    expect(screen.getByRole('textbox', { name: 'Input price' })).toHaveValue(
      '4'
    )
    expect(
      screen.getByRole('button', { name: 'Save model prices' })
    ).toBeEnabled()
    expect(
      screen.getByRole('button', { name: 'Convert to expression' })
    ).toBeVisible()
  }
)

function renderEditor(embedded = false) {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: [], vendors: [] },
  })
  vi.spyOn(api, 'post').mockImplementation(async (_url, request) => {
    const pricing = (request as { pricing: PricingValues }).pricing
    return {
      data: {
        success: true,
        data: {
          effective: {
            ...pricing,
            CompletionRatio: pricing.CompletionRatio ?? 1,
            CacheRatio: pricing.CacheRatio ?? 1,
            CreateCacheRatio: pricing.CreateCacheRatio ?? 1.25,
            ImageRatio: pricing.ImageRatio ?? 1,
          },
        },
      },
    }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <ModelPricingEditorPanel
        embedded={embedded}
        editData={{
          name: 'example-model',
          billingMode: 'tiered_expr',
          billingExpr: 'tier("base", p * 6.5 + c * 13 + cr * 1.3)',
        }}
        onSave={() => {}}
      />
    </QueryClientProvider>
  )
}

it('keeps the preview expanded and the save action outside the scrolling embedded form', () => {
  renderEditor(true)
  const scrollRegion = screen.getByRole('region', {
    name: 'Edit model pricing',
  })
  expect(scrollRegion).toHaveClass(
    'overflow-y-auto',
    'min-h-0',
    '@container/pricing-editor'
  )
  expect(
    within(scrollRegion).getByRole('complementary', { name: 'Preview' })
  ).toBeVisible()
  expect(
    within(scrollRegion).queryByRole('button', { name: 'Save model prices' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Save model prices' })
  ).toBeVisible()
  expect(
    screen.queryByRole('heading', { name: 'Edit model pricing' })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('textbox', { name: 'Model name' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('combobox', { name: 'Tier billing mode' })
  ).toBeVisible()
})

it('retains the model identity and heading when the editor is used standalone', () => {
  renderEditor()
  expect(
    screen.getByRole('heading', { name: 'Edit model pricing' })
  ).toBeVisible()
  expect(screen.getByRole('textbox', { name: 'Model name' })).toHaveValue(
    'example-model'
  )
  expect(screen.getByRole('textbox', { name: 'Model name' })).toBeDisabled()
})

it('updates expression preview for explicit free cache and removes an excluded cache price', () => {
  renderEditor(true)
  const preview = screen.getByRole('complementary', { name: 'Preview' })
  const cache = screen.getByRole('textbox', {
    name: 'Cache read billing price',
  })
  fireEvent.change(cache, { target: { value: '0' } })
  expect(cache).toHaveValue('0')
  expect(
    within(preview).getByText('tier("base", p * 6.5 + c * 13 + cr * 0)')
  ).toBeVisible()
  fireEvent.click(
    screen.getByRole('checkbox', { name: 'Include Cache read billing price' })
  )
  expect(cache).toBeDisabled()
  expect(
    within(preview).getByText('tier("base", p * 6.5 + c * 13)')
  ).toBeVisible()
})

function PricingFormFixture(props: {
  variant: 'default' | 'unset'
  onSave: () => Promise<void>
}) {
  const values = {
    ModelPrice: props.variant === 'default' ? '{"example-model":0.1}' : '{}',
    ModelRatio: '{}',
    CacheRatio: '{}',
    CreateCacheRatio: '{}',
    CompletionRatio: '{}',
    ImageRatio: '{}',
    AudioRatio: '{}',
    AudioCompletionRatio: '{}',
    BillingMode:
      props.variant === 'default' ? '{"example-model":"tiered_expr"}' : '{}',
    BillingExpr:
      props.variant === 'default'
        ? JSON.stringify({ 'example-model': 'tier("request", fixed(0.1))' })
        : '{}',
    DisplayBillingExpr: '{}',
    PluginBillingExpr: '{}',
    ExposeRatioEnabled: false,
  }
  const [actionsContainer, setActionsContainer] =
    useState<HTMLDivElement | null>(null)
  const form = useForm({ defaultValues: values })
  return (
    <>
      <header>
        <div ref={setActionsContainer} />
      </header>
      <SettingsPageProvider actionsContainer={actionsContainer}>
        <ModelRatioForm
          form={form}
          savedValues={values}
          channelModelNames={['example-model']}
          variant={props.variant}
          onSave={props.onSave}
          onReset={() => undefined}
          isSaving={false}
          isResetting={false}
        />
      </SettingsPageProvider>
    </>
  )
}

it.each(['default', 'unset'] as const)(
  'keeps the %s pricing workspace shrinkable and saves from its fixed action bar',
  async (variant) => {
    const user = userEvent.setup()
    const save = vi.fn(async () => undefined)
    vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: url === '/api/channel/models_enabled' ? ['example-model'] : [],
        vendors: [],
      },
    }))
    localStorage.removeItem('model-ratio-column-visibility')
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    clients.push(client)
    render(
      <QueryClientProvider client={client}>
        <PricingFormFixture variant={variant} onSave={save} />
      </QueryClientProvider>
    )
    const workspace = screen.getByRole('region', { name: 'Model prices' })
    expect(workspace).toHaveClass(
      'flex-1',
      'min-h-0',
      'grid-rows-[minmax(0,1fr)]'
    )
    await waitFor(() => expect(client.isFetching()).toBe(0))
    if (variant === 'default') {
      const toggle = screen.getByRole('switch', { name: 'Expose ratio API' })
      expect(screen.getByRole('banner')).toContainElement(toggle)
      const help = within(screen.getByRole('banner')).getByRole('button', {
        name: 'Learn more',
      })
      await user.click(help)
      expect(screen.getByRole('dialog')).toHaveTextContent(
        'Allow clients to query configured prices via `/api/ratio`.'
      )
      expect(toggle).not.toBeChecked()
      await user.keyboard('{Escape}')
      await waitFor(() =>
        expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      )
      expect(help).toHaveFocus()
      expect(toggle).toHaveAccessibleDescription(
        'Allow clients to query configured prices via `/api/ratio`.'
      )
      await user.click(toggle)
      expect(toggle).toBeChecked()
      await user.click(screen.getByRole('button', { name: 'Switch to JSON' }))
      expect(
        screen.getAllByRole('switch', { name: 'Expose ratio API' })
      ).toHaveLength(1)
      expect(
        screen.getByRole('switch', { name: 'Expose ratio API' })
      ).toBeChecked()
      await user.click(screen.getByRole('button', { name: 'Switch to Visual' }))
    } else {
      expect(
        screen.queryByRole('switch', { name: 'Expose ratio API' })
      ).not.toBeInTheDocument()
    }
    await user.click(await screen.findByRole('button', { name: 'Edit' }))
    if (variant === 'unset') {
      await user.click(
        screen.getByRole('combobox', { name: 'Tier billing mode' })
      )
      await user.click(await screen.findByRole('option', { name: 'Per-call' }))
    }
    const price = screen.getByRole('textbox', { name: 'Price per request' })
    await user.clear(price)
    await user.type(price, '0.25')
    const region = screen.getByRole('region', { name: 'Edit model pricing' })
    const editor = region.closest('form')
    if (!editor) throw new Error('Pricing editor form not found')
    // The page top bar has its own Save; this one is the editor's action bar.
    const button = within(editor).getByRole('button', {
      name: 'Save model prices',
    })
    expect(region).not.toContainElement(button)
    expect(button.parentElement?.parentElement).toHaveClass('shrink-0')
    await user.click(button)
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Confirm price changes',
    })
    expect(save).not.toHaveBeenCalled()
    await user.click(
      within(dialog).getByRole('button', { name: 'Confirm and save' })
    )
    await waitFor(() => expect(save).toHaveBeenCalledOnce())
    expect(save).toHaveBeenCalledWith(
      expect.objectContaining({ ExposeRatioEnabled: variant === 'default' }),
      undefined
    )
  }
)

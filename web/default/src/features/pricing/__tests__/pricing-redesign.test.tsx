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
import { fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createJSONStorage } from 'zustand/middleware'

import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { ModelCard } from '../components/model-card'
import { ModelCostEstimator } from '../components/model-cost-estimator'
import { PricingGroupBar } from '../components/pricing-group-bar'
import { PricingSpotlight } from '../components/pricing-spotlight'
import { PricingTable } from '../components/pricing-table'
import { SearchBar } from '../components/search-bar'
import { getGroupRatioLabels } from '../lib/model-helpers'
import type { PricingModel } from '../types'

function makeModel(overrides: Partial<PricingModel> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'claude-sonnet-4-6',
    vendor_name: 'Anthropic',
    vendor_icon: 'Anthropic',
    quota_type: 0,
    model_ratio: 1.5, // $3 / 1M input
    completion_ratio: 5, // $15 / 1M output
    cache_ratio: 0.1, // $0.3 / 1M cache read
    enable_groups: ['default', 'discount'],
    group_ratio: { default: 1, discount: 0.5 },
    ...overrides,
  }
}

const originalStorage = useSystemConfigStore.persist.getOptions().storage

beforeEach(() => {
  const storage = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
    removeItem: (key: string) => storage.delete(key),
    clear: () => storage.clear(),
    key: (index: number) => [...storage.keys()][index] ?? null,
    get length() {
      return storage.size
    },
  })
  useSystemConfigStore.persist.setOptions({
    storage: createJSONStorage(() => localStorage),
  })
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'USD' },
  })
})

afterEach(() => {
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  vi.unstubAllGlobals()
  useSystemConfigStore.persist.setOptions({ storage: originalStorage })
})

describe('pricing redesign components', () => {
  it('renders group multipliers and toggles selected group in PricingGroupBar', async () => {
    const user = userEvent.setup()
    const onGroupChange = vi.fn()
    render(
      <PricingGroupBar
        groups={['default', 'discount']}
        groupFilter='all'
        onGroupChange={onGroupChange}
        groupDisplayNames={{ default: 'Default', discount: 'Discount Group' }}
        groupRatioLabels={getGroupRatioLabels([], {
          default: 1,
          discount: 0.65,
        })}
        showRechargePrice
      />
    )

    expect(screen.getByText('Recharge price')).toBeVisible()
    const discountBtn = screen.getByRole('button', {
      name: /Discount Group\s*x0\.65/,
    })
    await user.click(discountBtn)
    expect(onGroupChange).toHaveBeenCalledWith('discount')
  })

  it('orders spotlight models by backend recommended order and opens details on click', async () => {
    const user = userEvent.setup()
    const onModelClick = vi.fn()
    const models = [
      makeModel({ id: 1, model_name: 'model-a' }),
      makeModel({ id: 2, model_name: 'model-b' }),
      makeModel({ id: 3, model_name: 'model-c' }),
      makeModel({ id: 4, model_name: 'model-d' }),
      makeModel({ id: 5, model_name: 'model-e' }),
    ]
    render(
      <PricingSpotlight
        models={models}
        modelOrder={{
          recommended: ['model-e', 'model-c'],
          requests: ['model-b'],
          tokens: [],
        }}
        onModelClick={onModelClick}
      />
    )

    const buttons = screen.getAllByRole('button')
    expect(buttons).toHaveLength(4)
    expect(buttons[0]).toHaveTextContent('model-e')
    expect(buttons[1]).toHaveTextContent('model-c')
    expect(buttons[2]).toHaveTextContent('model-b')
    expect(buttons[3]).toHaveTextContent('model-a')

    await user.click(buttons[0])
    expect(onModelClick).toHaveBeenCalledWith('model-e')
  })

  it('calculates real token costs with group ratio and cache hit rate, and hides for dynamic models', async () => {
    const user = userEvent.setup()
    const model = makeModel()
    const { rerender } = render(
      <ModelCostEstimator
        model={model}
        selectedGroup='default'
        groupRatio={{ default: 1, discount: 0.5 }}
        usableGroup={{ default: 'Default', discount: 'Discount' }}
        groupDisplayNames={{ default: 'Default', discount: 'Discount' }}
        priceRate={1}
        usdExchangeRate={1}
        showRechargePrice={false}
      />
    )

    // Default: 50K input ($3/1M => $0.15) + 10K output ($15/1M => $0.15) = $0.30
    expect(screen.getByText('$0.3')).toBeVisible()

    // Switch to discount group (x0.5) => $0.15
    await user.click(screen.getByRole('button', { name: 'Discount' }))
    expect(screen.getByText('$0.15')).toBeVisible()

    // Increase cache hit rate to 50% on 50K input at x0.5:
    // fresh 25K * $1.5/1M ($0.0375) + cached 25K * $0.15/1M ($0.00375) + out 10K * $7.5/1M ($0.075) = $0.11625
    const sliders = screen.getAllByRole('slider')
    fireEvent.change(sliders[2], { target: { value: '50' } })
    expect(screen.getByText('$0.11625')).toBeVisible()

    // Hide estimator for dynamic tiered_expr models
    rerender(
      <ModelCostEstimator
        model={makeModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", p * 2 + c * 8)',
        })}
        groupRatio={{ default: 1 }}
        usableGroup={{ default: 'Default' }}
        priceRate={1}
        usdExchangeRate={1}
        showRechargePrice={false}
      />
    )
    expect(screen.queryByLabelText('Cost Estimator')).not.toBeInTheDocument()
  })
  it('hides a single group and shows the actual tenant range when models differ', () => {
    const models = [0.5, 2].map((ratio) =>
      makeModel({
        tenant_pricing: true,
        group_ratio: { default: ratio },
        enable_groups: ['default'],
      })
    )
    const props = {
      groupFilter: 'all',
      onGroupChange: vi.fn(),
      showRechargePrice: false,
      groupRatioLabels: getGroupRatioLabels(models, { default: 2, pro: 0 }),
    }
    const { rerender } = render(
      <PricingGroupBar {...props} groups={['default']} />
    )
    expect(screen.queryByText('Active Group')).toBeNull()
    rerender(<PricingGroupBar {...props} groups={['default', 'pro']} />)
    expect(screen.getByText('x0.5–2')).toBeVisible()
    expect(screen.getByText('x0')).toBeVisible()
  })

  it('shows membership and wallet prices on cards and estimates the selected fifth group', async () => {
    const user = userEvent.setup()
    const ratios = { default: 1, second: 1, third: 2, fourth: 0.25, fifth: 0.5 }
    const model = makeModel({
      enable_groups: Object.keys(ratios),
      group_ratio: ratios,
      membership_group_ratio: { ...ratios, fifth: 0.4 },
    })
    render(
      <>
        <ModelCard model={model} selectedGroup='fifth' onClick={vi.fn()} />
        <ModelCostEstimator
          model={model}
          selectedGroup='fifth'
          groupRatio={ratios}
          usableGroup={{
            default: '',
            second: '',
            third: '',
            fourth: '',
            fifth: '',
          }}
          priceRate={1}
          usdExchangeRate={1}
          showRechargePrice={false}
        />
      </>
    )
    const prices = screen.getByRole('group', { name: 'Pricing' })
    expect(prices).toHaveTextContent(
      /Membership quota price.*\$1\.2 .*Wallet price.*\$1\.5 /
    )
    const estimator = within(
      screen.getByRole('region', { name: 'Cost Estimator' })
    )
    expect(
      estimator.getByRole('button', { name: 'fifth', pressed: true })
    ).toBeVisible()
    expect(estimator.getByText('$0.12')).toBeVisible()
    expect(estimator.getByText('$0.15')).toBeVisible()
    await user.click(estimator.getByRole('button', { name: 'fourth' }))
    expect(estimator.getByText('$0.075')).toBeVisible()
    expect(estimator.queryByText('Membership quota price')).toBeNull()
  })

  it('compares both balances in the cheapest group when membership changes the best offer', () => {
    const model = makeModel({
      membership_group_ratio: { default: 0.4, discount: 0.5 },
    })
    render(
      <>
        <ModelCard model={model} onClick={vi.fn()} />
        <ModelCostEstimator
          model={model}
          groupRatio={{ default: 1, discount: 0.5 }}
          usableGroup={{ discount: '', default: '' }}
          priceRate={1}
          usdExchangeRate={1}
          showRechargePrice={false}
        />
      </>
    )
    expect(screen.getByRole('group', { name: 'Pricing' })).toHaveTextContent(
      /Membership quota price.*\$1\.2 .*Wallet price.*\$3 /
    )
    expect(
      screen.getByRole('button', { name: 'default', pressed: true })
    ).toBeVisible()
    const estimator = within(
      screen.getByRole('region', { name: 'Cost Estimator' })
    )
    expect(estimator.getByText('$0.12')).toBeVisible()
    expect(estimator.getByText('$0.3')).toBeVisible()
  })

  it('keeps the same group across a price tie even when the API lists groups in reverse order', async () => {
    const user = userEvent.setup()
    const ratios = { premium: 1, standard: 0.85, code: 0.85 }
    const model = makeModel({
      enable_groups: ['standard', 'code', 'premium'],
      group_ratio: ratios,
      membership_group_ratio: { ...ratios, premium: 0.85 },
    })
    render(
      <>
        <ModelCard model={model} onClick={vi.fn()} />
        <ModelCostEstimator
          model={model}
          groupRatio={ratios}
          usableGroup={{ premium: '', code: '', standard: '' }}
          priceRate={1}
          usdExchangeRate={1}
          showRechargePrice={false}
        />
      </>
    )
    expect(screen.getByText('Groups').parentElement).toHaveTextContent('code')
    const estimator = within(
      screen.getByRole('region', { name: 'Cost Estimator' })
    )
    expect(
      estimator.getByRole('button', { name: 'code', pressed: true })
    ).toBeVisible()
    expect(estimator.getByText('$0.255')).toBeVisible()
    expect(estimator.queryByText('Membership quota price')).toBeNull()
    await user.click(estimator.getByRole('button', { name: 'premium' }))
    expect(estimator.getByText('Membership quota price')).toBeVisible()
    expect(estimator.getByText('$0.3')).toBeVisible()
  })

  it('preserves task units and never invents token prices for unavailable task rates', () => {
    const task = makeModel({
      model_name: 'unset',
      billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
    })
    const models = [
      task,
      {
        ...task,
        id: 2,
        model_name: 'seconds',
        billing_mode: 'tiered_expr',
        billing_expr: 'tier("base", u("seconds") * 0.4)',
      },
      makeModel({
        id: 3,
        model_name: 'images',
        billing_mode: 'tiered_expr',
        billing_expr: 'tier("base", u("images") * 0.08)',
        billing_usage_schema: {
          images: { type: 'number', unit: 'count', unitLabel: { en: 'image' } },
        },
      }),
      makeModel({
        id: 4,
        model_name: 'special',
        billing_mode: 'tiered_expr',
        billing_expr: 'tier("base", max(p, c))',
      }),
    ]
    render(
      <>
        <PricingSpotlight
          models={models}
          onModelClick={vi.fn()}
          tokenUnit='K'
        />
        <ModelCostEstimator
          model={task}
          groupRatio={{ default: 1 }}
          usableGroup={{ default: '' }}
          priceRate={1}
          usdExchangeRate={1}
          showRechargePrice={false}
        />
      </>
    )
    const buttons = screen.getAllByRole('button')
    expect(buttons[0]).toHaveTextContent(
      'Usage-based billing · price not configured'
    )
    expect(buttons[1]).toHaveTextContent(/\$0\.2\s*\/ s/)
    expect(buttons[2]).toHaveTextContent(/\$0\.04\s*\/ image/)
    expect(buttons[3]).toHaveTextContent('Special billing expression')
    expect(screen.queryByText(/1K|1M/)).toBeNull()
    expect(screen.queryByRole('region', { name: 'Cost Estimator' })).toBeNull()
  })

  it('selects the current search without stealing focus from an open drawer', () => {
    render(<SearchBar value='claude' onChange={vi.fn()} onClear={vi.fn()} />)
    const input = screen.getByRole<HTMLInputElement>('textbox')
    fireEvent.keyDown(document, { key: 'k', metaKey: true })
    expect(input).toHaveFocus()
    expect(input.selectionEnd).toBe(6)
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(input).not.toHaveFocus()
    render(
      <div role='dialog'>
        <input type='search' />
      </div>
    )
    const field = screen.getByRole('searchbox')
    field.focus()
    fireEvent.keyDown(field, { key: 'k', ctrlKey: true })
    expect(field).toHaveFocus()
  })

  it('copies the table model ID independently and opens details once with the keyboard', async () => {
    const user = userEvent.setup()
    const onModelClick = vi.fn()
    const model = makeModel()
    render(<PricingTable models={[model]} onModelClick={onModelClick} />)
    await user.click(screen.getByRole('button', { name: 'Copy model name' }))
    expect(await navigator.clipboard.readText()).toBe(model.model_name)
    expect(onModelClick).not.toHaveBeenCalled()
    const link = screen.getByRole('button', { name: model.model_name })
    link.focus()
    await user.keyboard('{Enter}')
    expect(onModelClick).toHaveBeenCalledExactlyOnceWith(model.model_name)
  })
})

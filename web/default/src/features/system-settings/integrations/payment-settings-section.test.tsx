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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState, type ComponentProps } from 'react'
import { toast } from 'sonner'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../components/settings-page-context'
import type { SystemOptionsResponse } from '../types'
import { ALIPAY_TOPUP_BONUS_OPTION } from './alipay-bonus-config'
import { PaymentSettingsSection } from './payment-settings-section'

vi.mock('@/features/membership/api', () => ({
  getMembershipAdminConfig: async () => ({}),
}))

type Props = ComponentProps<typeof PaymentSettingsSection>
const defaults: Props = {
  defaultValues: {
    PayAddress: '',
    EpayId: '',
    EpayKey: '',
    EpaySignType: 'MD5',
    EpayMerchantPrivateKey: '',
    EpayPlatformPublicKey: '',
    Price: 1,
    MinTopUp: 1,
    CustomCallbackAddress: '',
    PayMethods: '[]',
    AmountOptions: '[100]',
    AmountDiscount: '{}',
    StripeApiSecret: '',
    StripeWebhookSecret: '',
    StripePriceId: '',
    StripeUnitPrice: 1,
    StripeMinTopUp: 1,
    StripePromotionCodesEnabled: false,
    CreemApiKey: '',
    CreemWebhookSecret: '',
    CreemTestMode: false,
    CreemProducts: '[]',
  },
  waffoDefaultValues: {
    WaffoEnabled: false,
    WaffoApiKey: '',
    WaffoPrivateKey: '',
    WaffoPublicCert: '',
    WaffoSandboxPublicCert: '',
    WaffoSandboxApiKey: '',
    WaffoSandboxPrivateKey: '',
    WaffoSandbox: false,
    WaffoMerchantId: '',
    WaffoCurrency: 'USD',
    WaffoUnitPrice: 1,
    WaffoMinTopUp: 1,
    WaffoNotifyUrl: '',
    WaffoReturnUrl: '',
    WaffoPayMethods: '[]',
  },
  waffoPancakeDefaultValues: {
    WaffoPancakeMerchantID: '',
    WaffoPancakePrivateKey: '',
    WaffoPancakeReturnURL: '',
  },
  complianceDefaults: {
    confirmed: true,
    termsVersion: 'v1',
    confirmedAt: 0,
    confirmedBy: 0,
  },
}

function PaymentFixture() {
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <SettingsPageProvider actionsContainer={actions}>
      <div ref={setActions} />
      <PaymentSettingsSection {...defaults} />
    </SettingsPageProvider>
  )
}

const optionResponse = (
  raw: string | undefined,
  supported = true
): SystemOptionsResponse => ({
  success: true,
  message: '',
  alipay_topup_bonus_supported: supported || undefined,
  data:
    raw === undefined ? [] : [{ key: ALIPAY_TOPUP_BONUS_OPTION, value: raw }],
})

function renderSettings(response: SystemOptionsResponse) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  let current = response
  const get = vi.spyOn(api, 'get').mockImplementation(async () => ({
    data: current,
  }))
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, request) => {
    current = optionResponse((request as { value: string }).value)
    return { data: { success: true } }
  })
  client.setQueryData(
    ['system-options'],
    optionResponse('{"enabled":true,"tiers_bps":{"900":900}}')
  )
  render(
    <QueryClientProvider client={client}>
      <PaymentFixture />
    </QueryClientProvider>
  )
  return {
    get,
    put,
    user: userEvent.setup(),
    setResponse: (response: SystemOptionsResponse) => {
      current = response
    },
  }
}

const enterEpay = (user: ReturnType<typeof userEvent.setup>) =>
  user.click(screen.getByRole('tab', { name: 'Epay' }))
const saveSettings = (user: ReturnType<typeof userEvent.setup>) =>
  user.click(screen.getByRole('button', { name: 'Save all settings' }))
const enabledSwitch = () =>
  screen.findByRole('switch', { name: 'Enable Alipay top-up bonus' })
const importDiscountsButton = () =>
  screen.findByRole('button', {
    name: 'Import missing tiers from saved discounts',
  })

afterEach(() => vi.restoreAllMocks())

describe('Alipay top-up bonus settings', () => {
  it('imports all saved discount tiers as an editable draft without enabling the bonus', async () => {
    const response = optionResponse('{"enabled":false,"tiers_bps":{}}')
    response.data.push({
      key: 'payment_setting.amount_discount',
      value:
        '{"10":1,"50":1,"100":0.98,"200":0.96,"500":0.94,"800":0.92,"1000":0.9}',
    })
    const settings = renderSettings(response)
    await enterEpay(settings.user)
    const importButton = await importDiscountsButton()
    expect(screen.queryByRole('textbox', { name: 'Bonus rate (%)' })).toBeNull()
    await settings.user.click(importButton)
    const amountFields = screen.getAllByRole<HTMLInputElement>('textbox', {
      name: 'Base credit amount',
    })
    const percentFields = screen.getAllByRole<HTMLInputElement>('textbox', {
      name: 'Bonus rate (%)',
    })
    expect(amountFields.map((input) => input.value)).toEqual([
      '100',
      '200',
      '500',
      '800',
      '1000',
    ])
    expect(percentFields.map((input) => input.value)).toEqual([
      '2',
      '4',
      '6',
      '8',
      '10',
    ])
    expect(await enabledSwitch()).not.toBeChecked()
    expect(settings.put).not.toHaveBeenCalled()
    await saveSettings(settings.user)
    await waitFor(() =>
      expect(settings.put).toHaveBeenCalledExactlyOnceWith('/api/option/', {
        key: ALIPAY_TOPUP_BONUS_OPTION,
        value:
          '{"enabled":false,"tiers_bps":{"100":200,"200":400,"500":600,"800":800,"1000":1000}}',
      })
    )
  })

  it('fills only missing tiers and keeps the edited rates and enabled state', async () => {
    const response = optionResponse(
      '{"enabled":true,"tiers_bps":{"100":300,"200":500}}'
    )
    response.data.push({
      key: 'payment_setting.amount_discount',
      value:
        '{"100":0.98,"200":0.96,"500":0.94,"800":0.99995,"900":0.999999,"1000":1.1,"2000":-0.9}',
    })
    const settings = renderSettings(response)
    await enterEpay(settings.user)
    const firstTier = within(
      await screen.findByRole('group', { name: 'Bonus tier 1' })
    )
    const amount = firstTier.getByLabelText('Base credit amount')
    const percent = firstTier.getByLabelText('Bonus rate (%)')
    await settings.user.clear(amount)
    await settings.user.type(amount, '300')
    await settings.user.click(await importDiscountsButton())
    await settings.user.clear(percent)
    await settings.user.type(percent, '7')
    expect(await enabledSwitch()).toBeChecked()
    await saveSettings(settings.user)
    await waitFor(() =>
      expect(settings.put).toHaveBeenCalledExactlyOnceWith('/api/option/', {
        key: ALIPAY_TOPUP_BONUS_OPTION,
        value:
          '{"enabled":true,"tiers_bps":{"100":200,"200":500,"300":700,"500":600,"800":1}}',
      })
    )
  })

  it('does not import a partially invalid saved discount map', async () => {
    const response = optionResponse('{"enabled":false,"tiers_bps":{}}')
    response.data.push({
      key: 'payment_setting.amount_discount',
      value: '{"100":0.98,"200":"0.96"}',
    })
    const settings = renderSettings(response)
    await enterEpay(settings.user)
    expect(await enabledSwitch()).toBeEnabled()
    expect(
      screen.queryByRole('button', {
        name: 'Import missing tiers from saved discounts',
      })
    ).toBeNull()
  })

  it('keeps a concurrent pause when saving an import draft', async () => {
    const showError = vi.spyOn(toast, 'error')
    const response = optionResponse('{"enabled":true,"tiers_bps":{"100":200}}')
    response.data.push({
      key: 'payment_setting.amount_discount',
      value: '{"100":0.98,"200":0.96}',
    })
    const settings = renderSettings(response)
    await enterEpay(settings.user)
    await settings.user.click(await importDiscountsButton())
    settings.setResponse(
      optionResponse('{"enabled":false,"tiers_bps":{"100":200}}')
    )
    await saveSettings(settings.user)
    await waitFor(() =>
      expect(showError).toHaveBeenCalledWith(
        'Alipay bonus settings changed. Reload the page before editing them again.'
      )
    )
    expect(settings.put).not.toHaveBeenCalled()
  })

  it('loads fresh settings, saves the switch and all tiers as one option, and reloads them when closed', async () => {
    const settings = renderSettings(
      optionResponse(
        '{"enabled":false,"tiers_bps":{"100":200,"200":1,"300":10000}}'
      )
    )
    await enterEpay(settings.user)
    const toggle = await enabledSwitch()
    expect(toggle).not.toBeChecked()
    expect(
      screen
        .getAllByRole('textbox', { name: 'Bonus rate (%)' })
        .map((input) => (input as HTMLInputElement).value)
    ).toEqual(['2', '0.01', '100'])
    expect(
      screen.getAllByText('Available through a custom amount.')
    ).toHaveLength(2)
    await settings.user.click(toggle)
    await saveSettings(settings.user)
    await waitFor(() =>
      expect(settings.put).toHaveBeenCalledWith('/api/option/', {
        key: ALIPAY_TOPUP_BONUS_OPTION,
        value: '{"enabled":true,"tiers_bps":{"100":200,"200":1,"300":10000}}',
      })
    )
    expect(settings.put).toHaveBeenCalledTimes(1)
    expect(settings.get.mock.calls.length).toBeGreaterThanOrEqual(2)
    await waitFor(() => expect(toggle).toBeEnabled())
    await settings.user.click(toggle)
    await saveSettings(settings.user)
    await waitFor(() =>
      expect(settings.put).toHaveBeenLastCalledWith('/api/option/', {
        key: ALIPAY_TOPUP_BONUS_OPTION,
        value: '{"enabled":false,"tiers_bps":{"100":200,"200":1,"300":10000}}',
      })
    )
    await settings.user.click(screen.getByRole('tab', { name: 'General' }))
    await enterEpay(settings.user)
    expect(await enabledSwitch()).not.toBeChecked()
    expect(
      screen.getAllByRole('textbox', { name: 'Base credit amount' })
    ).toHaveLength(3)
  })

  it('rejects empty enabled, duplicate, oversized, and over-precise tiers before saving', async () => {
    const settings = renderSettings(
      optionResponse('{"enabled":false,"tiers_bps":{}}')
    )
    await enterEpay(settings.user)
    await settings.user.click(await enabledSwitch())
    await saveSettings(settings.user)
    expect(
      screen.getByText('Add at least one tier to enable the Alipay bonus.')
    ).toBeVisible()
    await settings.user.click(screen.getByRole('button', { name: 'Add tier' }))
    await settings.user.click(screen.getByRole('button', { name: 'Add tier' }))
    const first = within(screen.getByRole('group', { name: 'Bonus tier 1' }))
    const second = within(screen.getByRole('group', { name: 'Bonus tier 2' }))
    await settings.user.type(first.getByLabelText('Base credit amount'), '100')
    await settings.user.type(first.getByLabelText('Bonus rate (%)'), '2.001')
    const secondBase = second.getByLabelText('Base credit amount')
    await settings.user.type(secondBase, '100')
    await settings.user.type(second.getByLabelText('Bonus rate (%)'), '2')
    expect(screen.getAllByText('Base amounts must be unique.')).toHaveLength(2)
    await settings.user.clear(secondBase)
    await settings.user.type(secondBase, '9007199254740992')
    await saveSettings(settings.user)
    expect(
      screen.getByText('Enter a whole number from 1 to 9,007,199,254,740,991.')
    ).toBeVisible()
    expect(
      screen.getByText('Enter 0.01 to 100 with at most two decimal places.')
    ).toBeVisible()
    expect(settings.put).not.toHaveBeenCalled()
  })

  it.each([
    optionResponse('{"enabled":true,"tiers_bps":{"100":200}}', false),
    optionResponse(undefined),
  ])(
    'requires a fresh capability marker and option row even when cached settings exist',
    async (response) => {
      const settings = renderSettings(response)
      await enterEpay(settings.user)
      expect(
        await screen.findByText(
          'Alipay bonus settings are unavailable. Refresh to try again.'
        )
      ).toBeVisible()
      expect(
        screen.queryByRole('switch', { name: 'Enable Alipay top-up bonus' })
      ).toBeNull()
      await saveSettings(settings.user)
      expect(settings.put).not.toHaveBeenCalled()
    }
  )

  it('keeps the draft after a failed save and after losing server capability', async () => {
    const saved = optionResponse('{"enabled":true,"tiers_bps":{"100":200}}')
    const settings = renderSettings(saved)
    await enterEpay(settings.user)
    await enabledSwitch()
    const input = screen.getByLabelText('Bonus rate (%)')
    await settings.user.clear(input)
    await settings.user.type(input, '3,25')
    settings.put.mockResolvedValueOnce({
      data: { success: false, message: 'Update failed' },
    })
    await saveSettings(settings.user)
    await waitFor(() => expect(settings.put).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(input).toBeEnabled())
    expect(input).toHaveValue('3,25')

    settings.setResponse({ ...saved, alipay_topup_bonus_supported: undefined })
    await saveSettings(settings.user)
    expect(
      await screen.findByText(
        'Alipay bonus settings are unavailable. Refresh to try again.'
      )
    ).toBeVisible()
    expect(settings.put).toHaveBeenCalledTimes(1)

    settings.setResponse(saved)
    await settings.user.click(screen.getByRole('button', { name: 'Retry' }))
    await enabledSwitch()
    expect(screen.getByLabelText('Bonus rate (%)')).toHaveValue('3,25')
    await saveSettings(settings.user)
    await waitFor(() =>
      expect(settings.put).toHaveBeenLastCalledWith('/api/option/', {
        key: ALIPAY_TOPUP_BONUS_OPTION,
        value: '{"enabled":true,"tiers_bps":{"100":325}}',
      })
    )
  })

  it('can explicitly replace an invalid persisted value with a disabled configuration', async () => {
    const settings = renderSettings({
      ...optionResponse('{"enabled":true,"tiers_bps":{"100":200,"100":300}}'),
      alipay_topup_bonus_invalid: true,
    })
    await enterEpay(settings.user)
    await enabledSwitch()
    expect(
      screen.getByText(
        'The saved Alipay bonus settings are invalid. Enter a new configuration to replace them.'
      )
    ).toBeVisible()
    await settings.user.click(
      screen.getByRole('button', { name: 'Replace invalid settings' })
    )
    await saveSettings(settings.user)
    await waitFor(() =>
      expect(settings.put).toHaveBeenCalledWith('/api/option/', {
        key: ALIPAY_TOPUP_BONUS_OPTION,
        value: '{"enabled":false,"tiers_bps":{}}',
      })
    )
  })
})

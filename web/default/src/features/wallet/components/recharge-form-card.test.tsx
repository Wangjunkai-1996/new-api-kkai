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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { useState, type ComponentProps } from 'react'
import { describe, expect, it, vi } from 'vitest'

import { alipayBonusPricing, paymentQuote } from '../payment-flow-fixtures'
import { RechargeFormCard } from './recharge-form-card'

function rechargeProps(minTopup = 1): ComponentProps<typeof RechargeFormCard> {
  return {
    topupInfo: {
      enable_online_topup: true,
      enable_stripe_topup: true,
      pay_methods: [
        { name: 'Alipay', type: 'alipay' },
        { name: 'WeChat Pay', type: 'wxpay', min_topup: 20 },
      ],
      min_topup: minTopup,
      stripe_min_topup: 1,
      amount_options: [10, 20],
      discount: { 20: 0.8 },
      enable_redemption: true,
    },
    presetAmounts: [{ value: 10 }, { value: 20, discount: 0.8 }],
    selectedPreset: 10,
    onSelectPreset: vi.fn(),
    topupAmount: 10,
    onTopupAmountChange: vi.fn(),
    paymentAmount: 10,
    calculating: false,
    paymentQuoteValid: true,
    selectedPaymentMethod: { name: 'Alipay', type: 'alipay' },
    onPaymentMethodSelect: vi.fn(),
    onPaymentSubmit: vi.fn(),
    paymentLoading: null,
    redemptionCode: '',
    onRedemptionCodeChange: vi.fn(),
    onRedeem: vi.fn(),
    redeeming: false,
  }
}

function InteractiveRecharge(props: { onAmount: (value: number) => void }) {
  const [amount, setAmount] = useState(10)
  const [preset, setPreset] = useState<number | null>(10)
  return (
    <RechargeFormCard
      {...rechargeProps()}
      topupAmount={amount}
      selectedPreset={preset}
      onTopupAmountChange={(value) => {
        props.onAmount(value)
        setAmount(value)
        setPreset(null)
      }}
      onSelectPreset={(value) => {
        setAmount(value.value)
        setPreset(value.value)
      }}
    />
  )
}

describe('wallet recharge design interactions', () => {
  it('keeps custom amount selection in the amount group and accepts only safe whole amounts', async () => {
    const onAmount = vi.fn()
    render(<InteractiveRecharge onAmount={onAmount} />)
    const amounts = screen.getByRole('group', { name: 'Select credit amount' })
    const custom = within(amounts).getByRole('button', {
      name: /Custom Amount/,
    })
    fireEvent.click(custom)
    expect(onAmount).toHaveBeenLastCalledWith(0)
    const input = screen.getByRole('textbox', { name: 'Custom Amount' })
    await waitFor(() => expect(input).toHaveFocus())
    expect(input).toHaveAttribute('inputmode', 'numeric')
    fireEvent.change(input, { target: { value: '12.5' } })
    expect(onAmount).toHaveBeenLastCalledWith(0)
    expect(
      screen.getByRole('button', { name: 'Review and Pay' })
    ).toBeDisabled()
    fireEvent.change(input, { target: { value: '9007199254740992' } })
    expect(onAmount).toHaveBeenLastCalledWith(0)
    fireEvent.change(input, { target: { value: '25' } })
    expect(onAmount).toHaveBeenLastCalledWith(25)
    expect(custom).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(custom)
    expect(input).toHaveValue('25')
    fireEvent.click(within(amounts).getByRole('button', { name: /^20 USD/ }))
    expect(
      screen.queryByRole('textbox', { name: 'Custom Amount' })
    ).not.toBeInTheDocument()
    expect(
      within(amounts).getByRole('button', { name: /^20 USD/ })
    ).toHaveAttribute('aria-pressed', 'true')
  })

  it('keeps channel minimums and never advertises configured amount discounts for Stripe', () => {
    const props = rechargeProps()
    const { rerender } = render(<RechargeFormCard {...props} />)
    expect(screen.getByRole('button', { name: /^WeChat Pay/ })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Stripe' }))
    expect(props.onPaymentMethodSelect).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'stripe' })
    )
    expect(screen.getByText('Up to 20% off')).toBeVisible()
    rerender(
      <RechargeFormCard
        {...props}
        topupAmount={20}
        selectedPreset={20}
        selectedPaymentMethod={{ name: 'Stripe', type: 'stripe' }}
      />
    )
    expect(screen.queryByText(/Up to .*% off/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Discount 20%/)).not.toBeInTheDocument()
    expect(screen.queryByText('You save')).not.toBeInTheDocument()
  })

  it('shows the chosen channel as text when only one channel qualifies', () => {
    const props = rechargeProps()
    if (!props.topupInfo) {
      throw new Error('Missing test configuration')
    }
    const topupInfo = { ...props.topupInfo, enable_stripe_topup: false }
    const { rerender } = render(
      <RechargeFormCard {...props} topupInfo={topupInfo} />
    )
    const methods = within(
      screen.getByRole('group', { name: 'Payment Method' })
    )
    expect(methods.getByText('Alipay', { selector: 'span' })).toBeVisible()
    expect(methods.queryByRole('button')).not.toBeInTheDocument()
    rerender(
      <RechargeFormCard
        {...props}
        topupInfo={topupInfo}
        selectedPaymentMethod={undefined}
      />
    )
    fireEvent.click(methods.getByRole('button', { name: 'Alipay' }))
    expect(props.onPaymentMethodSelect).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'alipay' })
    )
    rerender(
      <RechargeFormCard {...props} topupInfo={topupInfo} topupAmount={20} />
    )
    expect(methods.getByRole('button', { name: 'Alipay' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    expect(methods.getByRole('button', { name: 'WeChat Pay' })).toBeEnabled()
  })

  it('renders the API quote currency and credited amount while keeping payment-page adjustments explicit', () => {
    const props = rechargeProps()
    const quote = {
      ...paymentQuote(),
      expected_payment: { amount_minor: '12345', currency: 'JPY', exponent: 0 },
      payable_payment: null,
      pricing_mode: 'channel_adjusted' as const,
      credit_display: { amount: '50', unit: 'USD' },
    }
    render(
      <RechargeFormCard
        {...props}
        quote={quote}
        selectedPaymentMethod={{ name: 'Stripe', type: 'stripe' }}
      />
    )
    const summary = within(
      screen.getByRole('complementary', { name: 'Payment Summary' })
    )
    expect(summary.getByText('JPY')).toBeVisible()
    expect(summary.getByText('12,345')).toBeVisible()
    expect(summary.getByRole('status')).toHaveTextContent('50 USD')
    expect(summary.getByText('Order amount')).toBeVisible()
    expect(summary.queryByText('Amount due')).not.toBeInTheDocument()
    expect(
      summary.getByText(
        'The final amount includes any valid discounts and taxes shown on the payment page.'
      )
    ).toBeVisible()
  })

  it('uses the channel minimum and only suggests a nearby better bonus', () => {
    const props: ComponentProps<typeof RechargeFormCard> = {
      ...rechargeProps(125),
      alipayTopupBonus: {
        status: 'active',
        tier_selection: 'threshold',
        tiers_bps: { 100: 200, 500: 600 },
      },
      selectedPreset: null,
      topupAmount: 199,
    }
    const { rerender } = render(<RechargeFormCard {...props} />)
    const minimum = screen.getByRole('button', { name: /^125\s*\+2%$/ })
    expect(minimum).toHaveAttribute('aria-current', 'step')
    expect(
      screen.queryByRole('button', { name: /^Add .* for/ })
    ).not.toBeInTheDocument()
    rerender(<RechargeFormCard {...props} topupAmount={200} />)
    fireEvent.click(screen.getByRole('button', { name: /^Add .* for \+6%/ }))
    expect(props.onTopupAmountChange).toHaveBeenCalledWith(500)
    fireEvent.click(minimum)
    expect(props.onTopupAmountChange).toHaveBeenLastCalledWith(125)
  })

  it('shows Alipay bonus tiers and uses the signed quote for cash and credits', () => {
    const props: ComponentProps<typeof RechargeFormCard> = {
      ...rechargeProps(),
      topupInfo: {
        enable_online_topup: true,
        enable_stripe_topup: false,
        pay_methods: [
          { name: 'Alipay', type: 'alipay' },
          { name: 'WeChat Pay', type: 'wxpay' },
        ],
        min_topup: 1,
        stripe_min_topup: 1,
        amount_options: [10, 50, 100, 200, 500, 800, 1000],
        discount: { 100: 0.98, 200: 0.96, 500: 0.94, 800: 0.92, 1000: 0.9 },
      },
      presetAmounts: [
        { value: 10 },
        { value: 50 },
        { value: 100 },
        { value: 200 },
        { value: 500 },
        { value: 800 },
        { value: 1000 },
      ],
      alipayTopupBonus: {
        status: 'active',
        tiers_bps: { 100: 200, 200: 400, 500: 600, 800: 800, 1000: 1000 },
      },
      availableQuota: 500000,
      selectedPreset: 100,
      topupAmount: 100,
      quote: paymentQuote(alipayBonusPricing()),
    }
    const { rerender } = render(<RechargeFormCard {...props} />)
    const amounts = screen.getByRole('group', {
      name: 'Select base credit amount',
    })
    for (const name of [
      /^10 USD$/,
      /^50 USD$/,
      /^100 USD\s*\+2 USD\s*2% bonus$/,
      /^200 USD\s*\+8 USD\s*4% bonus$/,
      /^500 USD\s*\+30 USD\s*6% bonus$/,
      /^800 USD\s*\+64 USD\s*8% bonus$/,
      /^1,000 USD\s*\+100 USD\s*10% bonus$/,
    ]) {
      expect(within(amounts).getByRole('button', { name })).toBeVisible()
    }
    expect(
      screen.getByRole('heading', { name: /^Top-up bonus up to 10%$/ })
    ).toBeVisible()
    const summary = within(
      screen.getByRole('complementary', { name: 'Payment Summary' })
    )
    expect(summary.getByText('CNY')).toBeVisible()
    expect(summary.getByText('100.00')).toBeVisible()
    expect(summary.getByText('102 USD')).toBeVisible()
    expect(summary.getByText('+2')).toBeVisible()
    expect(summary.queryByText('Original Price')).not.toBeInTheDocument()
    expect(summary.queryByText(/^You save/)).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /^Add .* for \+4%/ }))
    expect(props.onSelectPreset).toHaveBeenCalledWith({ value: 200 })
    expect(summary.getByText('Estimated balance after top-up')).toBeVisible()
    const discountedPayment = {
      amount_minor: '9800',
      currency: 'CNY',
      exponent: 2,
    }
    rerender(
      <RechargeFormCard
        {...props}
        selectedPaymentMethod={{ name: 'WeChat Pay', type: 'wxpay' }}
        quote={paymentQuote({
          payment_method: 'wxpay',
          expected_payment: discountedPayment,
          payable_payment: discountedPayment,
          credit_display: { amount: '100', unit: 'USD' },
        })}
      />
    )
    fireEvent.click(
      screen.getByRole('button', { name: 'Switch to Alipay for bonus credits' })
    )
    expect(props.onPaymentMethodSelect).toHaveBeenCalledWith(
      expect.objectContaining({ type: 'alipay' })
    )
    expect(screen.queryByText(/% bonus/)).not.toBeInTheDocument()
    expect(screen.getByText('Up to 10% off')).toBeVisible()
    expect(
      screen.getByRole('button', { name: /^100 USD\s*2% OFF$/ })
    ).toBeVisible()
    expect(summary.getByText('98.00')).toBeVisible()
    expect(summary.getByRole('status')).toHaveTextContent('100 USD')
    expect(summary.getByText('You save CNY 2.00')).toBeVisible()
  })

  it('keeps redemption collapsed until requested and preserves the redeem action', () => {
    const props = rechargeProps()
    render(<RechargeFormCard {...props} redemptionCode='EXAMPLE-CODE' />)
    expect(
      screen.getByRole('textbox', { name: 'Redemption Code' })
    ).not.toBeVisible()
    fireEvent.click(screen.getByText('Redeem with a code'))
    expect(
      screen.getByRole('textbox', { name: 'Redemption Code' })
    ).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Redeem' }))
    expect(props.onRedeem).toHaveBeenCalledOnce()
  })

  it.each([
    { calculating: true },
    { paymentQuoteValid: false },
    { purchaseDisabled: true },
    { paymentLoading: 'alipay' },
  ])(
    'keeps payment disabled when the current quote is not payable: %o',
    (state) => {
      render(<RechargeFormCard {...rechargeProps()} {...state} />)
      expect(
        screen.getByRole('button', { name: 'Review and Pay' })
      ).toBeDisabled()
    }
  )
})

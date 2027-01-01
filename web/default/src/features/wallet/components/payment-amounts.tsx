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
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'

import { formatYuan } from '../lib/campaign'
import { formatPaymentMoney } from '../lib/payment-flow'
import type {
  MoneyDTO,
  PaymentOrder,
  PaymentPricing,
  PaymentQuote,
} from '../payment-flow-types'
import { WalletCreditSummary } from './wallet-credit-summary'

function getDiscountBreakdown(
  payment: MoneyDTO | null,
  discountRate?: number
): { original: MoneyDTO; savings: MoneyDTO } | null {
  if (!payment || !discountRate || discountRate <= 0 || discountRate >= 1) {
    return null
  }
  const discountedMinor = Number(payment.amount_minor)
  if (!Number.isSafeInteger(discountedMinor) || discountedMinor <= 0) {
    return null
  }
  const originalMinor = Math.round(discountedMinor / discountRate)
  if (
    !Number.isSafeInteger(originalMinor) ||
    originalMinor <= discountedMinor
  ) {
    return null
  }
  return {
    original: { ...payment, amount_minor: String(originalMinor) },
    savings: {
      ...payment,
      amount_minor: String(originalMinor - discountedMinor),
    },
  }
}

export function PaymentAmounts(props: {
  pricing: PaymentPricing | PaymentOrder | PaymentQuote
  discountRate?: number
  variant?: 'default' | 'wallet'
  bonusAnimation?: { played: boolean }
}) {
  const { t, i18n } = useTranslation()
  const pricing = props.pricing
  const payable = pricing.payable_payment
  const promotion = pricing.promotion
  const order =
    (promotion || pricing.campaign) && 'display_status' in pricing
      ? pricing
      : undefined
  const receipt = order?.received_payment
  const displayedPayment = receipt ?? payable ?? pricing.expected_payment
  const discount =
    promotion || pricing.campaign
      ? null
      : getDiscountBreakdown(displayedPayment, props.discountRate)
  let paymentLabel = t('Order amount')
  if (receipt) {
    paymentLabel = t('Payment received')
  } else if (payable && (!order || order.display_status === 'pending')) {
    paymentLabel = t('Amount due')
  }
  const expectedCredit = order && order.display_status !== 'success'
  const creditLabel = expectedCredit
    ? t('Expected credited amount')
    : t('Credited Amount')
  const bonus =
    promotion && BigInt(promotion.bonus_quota) > 0n
      ? promotion.bonus_credit_display
      : null
  const bonusRow = bonus && (
    <div className='flex flex-wrap justify-between gap-2 text-xs'>
      <span className='text-muted-foreground'>
        {expectedCredit
          ? t('Expected bonus credits included')
          : t('Bonus credits included')}
      </span>
      <span className='min-w-0 text-right font-medium break-all tabular-nums'>
        {bonus.amount} {bonus.unit}
      </span>
    </div>
  )
  if (props.variant === 'wallet') {
    const formattedPayment = formatPaymentMoney(displayedPayment, i18n.language)
    const currency =
      formattedPayment !== '—' ? displayedPayment?.currency : undefined
    return (
      <div className='wallet-payment-pricing'>
        <WalletCreditSummary
          pricing={pricing}
          bonusAnimation={props.bonusAnimation}
          expiresAt={'expires_at' in pricing ? pricing.expires_at : undefined}
        />
        <div className='wallet-amount-due'>
          <span>{paymentLabel}</span>
          <span aria-live='polite'>
            <strong className='wallet-number'>
              {currency
                ? formattedPayment.slice(currency.length + 1)
                : formattedPayment}
            </strong>
            {currency && <small>{currency}</small>}
          </span>
        </div>
        {discount && (
          <Badge variant='secondary' className='w-fit text-[11px]'>
            {t('You save')}{' '}
            {formatPaymentMoney(discount.savings, i18n.language)}
          </Badge>
        )}
        {discount && (
          <div className='flex justify-between gap-3 text-xs'>
            <span className='text-muted-foreground'>{t('Original Price')}</span>
            <span className='min-w-0 text-right font-medium break-all tabular-nums line-through'>
              {formatPaymentMoney(discount.original, i18n.language)}
            </span>
          </div>
        )}
        {pricing.pricing_mode === 'channel_adjusted' && !payable && (
          <p className='text-muted-foreground text-xs'>
            {t(
              'The final amount includes any valid discounts and taxes shown on the payment page.'
            )}
          </p>
        )}
        {pricing.pricing_mode === 'unknown' && (
          <p className='text-muted-foreground text-xs'>
            {t('The original payment amount is being verified.')}
          </p>
        )}
      </div>
    )
  }
  return (
    <div className='space-y-3'>
      <div className='flex flex-wrap items-baseline justify-between gap-2'>
        <span className='text-muted-foreground text-sm'>{paymentLabel}</span>
        <strong className='text-2xl font-semibold break-all tabular-nums'>
          {formatPaymentMoney(displayedPayment, i18n.language)}
        </strong>
      </div>
      {discount && (
        <>
          <div className='flex flex-wrap justify-between gap-2 text-sm'>
            <span className='text-muted-foreground'>{t('Original Price')}</span>
            <span className='text-muted-foreground font-medium break-all tabular-nums line-through'>
              {formatPaymentMoney(discount.original, i18n.language)}
            </span>
          </div>
          <div className='flex flex-wrap justify-between gap-2 text-sm'>
            <span className='text-muted-foreground'>{t('You save')}</span>
            <span className='font-medium break-all text-emerald-700 tabular-nums dark:text-emerald-300'>
              {formatPaymentMoney(discount.savings, i18n.language)}
            </span>
          </div>
        </>
      )}
      {pricing.pricing_mode === 'channel_adjusted' && !payable && (
        <p className='text-muted-foreground text-sm'>
          {t(
            'The final amount includes any valid discounts and taxes shown on the payment page.'
          )}
        </p>
      )}
      {pricing.pricing_mode === 'unknown' && (
        <p className='text-muted-foreground text-sm'>
          {t('The original payment amount is being verified.')}
        </p>
      )}
      <div className='flex flex-wrap justify-between gap-2 text-sm'>
        <span className='text-muted-foreground'>{creditLabel}</span>
        <span className='font-medium break-all'>
          {pricing.credit_display
            ? `${pricing.credit_display.amount} ${pricing.credit_display.unit}`
            : t('Not available')}
        </span>
      </div>
      {pricing.campaign && (
        <div className='flex flex-wrap justify-between gap-2 text-sm'>
          <span>
            {pricing.campaign.name === '元旦充值特惠'
              ? t('New Year offer')
              : pricing.campaign.name}{' '}
            ·{' '}
            {t('{{rate}}% of regular price', {
              rate: pricing.campaign.rate_bps / 100,
            })}
          </span>
          <strong>
            {t('You save')} {formatYuan(pricing.campaign.saved_minor)}
          </strong>
        </div>
      )}
      {bonusRow}
    </div>
  )
}

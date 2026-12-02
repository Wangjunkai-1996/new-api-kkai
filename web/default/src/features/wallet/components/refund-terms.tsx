import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'

import { formatPaymentMoney } from '../lib/payment-flow'
import type { PaymentQuote } from '../payment-flow-types'

export function RefundTerms({
  terms,
}: {
  terms: NonNullable<PaymentQuote['refund_terms']>
}) {
  const { t, i18n } = useTranslation()
  const amount = formatPaymentMoney(
    {
      amount_minor: terms.price_numerator,
      currency: terms.currency,
      exponent: terms.currency_exponent,
    },
    i18n.language
  )
  return (
    <p className='mt-3 text-sm break-words'>
      {t('For refunds, used credits are billed at the original regular price.')}{' '}
      {t('{{amount}} per {{quota}} quota units', {
        amount,
        quota: terms.price_denominator,
      })}{' '}
      · {t('Terms version')} {terms.version}
      {!!terms.fee_rate_bps && (
        <span className='mt-1 block'>
          {t(
            'A fee of {{rate}}% is deducted from the refundable amount for each order.',
            {
              rate: new Intl.NumberFormat(toIntlLocale(i18n.language)).format(
                terms.fee_rate_bps / 100
              ),
            }
          )}
        </span>
      )}
    </p>
  )
}

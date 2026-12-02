import { formatPaymentMoney } from '@/features/wallet/lib/payment-flow'
import { toIntlLocale } from '@/i18n/languages'
import {
  formatBillingCurrencyFromUSD,
  getCurrencyDisplay,
} from '@/lib/currency'

import type { RefundItem } from './refund-api'

// Wallet amounts are int64 strings. Convert the configured decimal rates to
// integer ratios before scaling so a large credit never loses its last digits.
function decimalRatio(value: number) {
  const [base, exponent = '0'] = String(value).split('e')
  const [whole, fraction = ''] = base.split('.')
  const scale = fraction.length - Number(exponent)
  return {
    numerator: BigInt(whole + fraction) * 10n ** BigInt(Math.max(-scale, 0)),
    denominator: 10n ** BigInt(Math.max(scale, 0)),
  }
}

export function refundWalletValue(
  quota: string | null | undefined,
  language: string,
  compactPrecision = false
) {
  if (quota == null) return '—'
  const { meta, config } = getCurrencyDisplay()
  if (compactPrecision && Number.isSafeInteger(Number(quota))) {
    return formatBillingCurrencyFromUSD(Number(quota) / config.quotaPerUnit, {
      abbreviate: false,
      digitsLarge: 2,
      digitsSmall: 10,
      locale: toIntlLocale(language),
    })
  }
  // Refunds always show a wallet denomination, including on token-display sites.
  const rate = decimalRatio(meta.kind === 'tokens' ? 1 : meta.exchangeRate)
  const unit = decimalRatio(config.quotaPerUnit)
  const formatter = new Intl.NumberFormat(toIntlLocale(language), {
    style: meta.kind === 'custom' ? 'decimal' : 'currency',
    currency: meta.kind === 'currency' ? meta.currencyCode : 'USD',
    currencyDisplay: 'narrowSymbol',
    minimumFractionDigits: 0,
    maximumFractionDigits: 0,
  })
  const raw = BigInt(quota)
  const numerator = (raw < 0n ? -raw : raw) * rate.numerator * unit.denominator
  const denominator = rate.denominator * unit.numerator
  const scale = 10n ** 12n
  const scaled = (numerator * scale + denominator / 2n) / denominator
  const whole = scaled / scale
  const fraction = (scaled % scale)
    .toString()
    .padStart(12, '0')
    .replace(/0+$/, '')
  let signedWhole: bigint | number = whole
  if (raw < 0n) signedWhole = whole === 0n ? -0 : -whole
  const parts = formatter.formatToParts(signedWhole)
  const lastInteger = parts.map((p) => p.type).lastIndexOf('integer')
  if (fraction) {
    const decimal =
      new Intl.NumberFormat(toIntlLocale(language))
        .formatToParts(1.1)
        .find((p) => p.type === 'decimal')?.value ?? '.'
    parts[lastInteger].value += decimal + fraction
  }
  const formatted = parts.map((p) => p.value).join('')
  const result =
    meta.kind === 'custom' ? `${meta.symbol} ${formatted}` : formatted
  return scaled === 0n && raw !== 0n ? `≈ ${result}` : result
}

export function refundRegularPrice(item: RefundItem, language: string) {
  const priceCurrency = item.paid ?? item.redemption_estimate?.online_price
  if (
    !priceCurrency ||
    !item.price_numerator ||
    !item.price_denominator ||
    !/^[1-9]\d*$/.test(item.price_numerator) ||
    !/^[1-9]\d*$/.test(item.price_denominator)
  ) {
    return null
  }
  const numerator = BigInt(item.price_numerator)
  const denominator = BigInt(item.price_denominator)
  const { config } = getCurrencyDisplay()
  // Prefer the price for one base wallet credit when the ratio scales exactly.
  const unit = Number.isSafeInteger(config.quotaPerUnit)
    ? BigInt(config.quotaPerUnit)
    : 1n
  const multiplier = unit % denominator === 0n ? unit / denominator : 1n
  const amount = formatPaymentMoney(
    { ...priceCurrency, amount_minor: String(numerator * multiplier) },
    language
  )
  const wallet = refundWalletValue(String(denominator * multiplier), language)
  // Flooring refundable cash is equivalent to rounding this deduction up once.
  const usage =
    item.consumed_quota == null
      ? null
      : formatPaymentMoney(
          {
            ...priceCurrency,
            amount_minor: String(
              (BigInt(item.consumed_quota) * numerator + denominator - 1n) /
                denominator
            ),
          },
          language
        )
  return { amount, wallet, usage }
}

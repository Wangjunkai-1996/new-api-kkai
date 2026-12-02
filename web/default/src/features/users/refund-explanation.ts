import type { TFunction } from 'i18next'

import { formatPaymentMoney } from '@/features/wallet/lib/payment-flow'
import type { MoneyDTO } from '@/features/wallet/payment-flow-types'
import { toIntlLocale } from '@/i18n/languages'

import { refundRegularPrice, refundWalletValue } from './refund-amounts'
import type { RefundCase, RefundItem, RefundQuote } from './refund-api'

export function isGiftCredit(item: RefundItem) {
  return [
    'checkin',
    'signup',
    'signup_invited',
    'invitation',
    'invitation_reward',
    'gift',
    'gift_redemption',
  ].includes(item.source_kind)
}

export function refundCashRows(
  t: TFunction,
  language: string,
  totals: Pick<
    RefundCase,
    'gross_totals' | 'fee_totals' | 'fee_rate_bps' | 'cash_totals'
  >,
  historical = false
): [string, string][] {
  const format = (amounts: MoneyDTO[]) =>
    amounts.map((m) => formatPaymentMoney(m, language)).join(' / ')
  const rows: [string, string][] = []
  let netLabel = t('Cash refund')
  if (
    totals.fee_rate_bps != null &&
    totals.gross_totals?.length &&
    totals.fee_totals?.length
  ) {
    const rate = new Intl.NumberFormat(toIntlLocale(language)).format(
      totals.fee_rate_bps / 100
    )
    netLabel = t('Refund after fees')
    rows.push(
      [t('Refund before fees'), format(totals.gross_totals)],
      [t('Refund fee ({{rate}}%)', { rate }), format(totals.fee_totals)]
    )
  }
  if (historical) netLabel = t('Originally quoted refund')
  rows.push([
    netLabel,
    totals.cash_totals?.length
      ? format(totals.cash_totals)
      : t('No refundable cash'),
  ])
  return rows
}

export function customerRefundExplanation(
  t: TFunction,
  language: string,
  refund: RefundQuote | RefundCase,
  labels: Record<string, string>
): string {
  const record = 'refund_id' in refund ? refund : undefined
  const money = (value: MoneyDTO | null | undefined) =>
    formatPaymentMoney(value ?? null, language)
  const lines = record
    ? [
        t('Hello, here are the details of your wallet refund.'),
        `${t('Refund ID')} · ${record.refund_id}`,
        `${t('Status')} · ${t(labels[record.state] ?? 'Under review')}`,
      ]
    : [
        refund.cash_totals?.length
          ? t('Hello, your estimated refund is {{amount}}.', {
              amount: refund.cash_totals.map(money).join(' / '),
              interpolation: { escapeValue: false },
            })
          : t('No refundable cash'),
        t(
          'This is a refund estimate. No payment has been issued under this quote.'
        ),
      ]
  const wallet = (value: string) => refundWalletValue(value, language)
  const line = (label: string, value: string) =>
    lines.push(`${label} · ${value}`)

  for (const [label, value] of refundCashRows(t, language, refund, !!record)) {
    line(label, value)
  }
  if (record) {
    const paid = record.paid_totals?.map(money).join(' / ')
    line(t('Refunded'), paid || t('None'))
  }
  if ('wallet_balance_quota' in refund && refund.wallet_balance_quota != null) {
    line(t('Wallet credit balance'), wallet(refund.wallet_balance_quota))
  }
  lines.push(
    t(
      'Your wallet balance shows available credits. Each refund is calculated in the currency shown for that order.'
    )
  )
  if (refund.fee_rate_bps) {
    lines.push(
      t(
        'Usage at the regular price, prior refunds, fees and chargebacks are deducted before calculating the fee on this refund. Each order has a minimum refund of zero.'
      )
    )
  }
  for (const [index, item] of (refund.items ?? []).entries()) {
    lines.push('')
    const redemption = item.redemption_estimate
    if (item.redemption_id) {
      line(t('Credit from a redemption code'), `#${item.redemption_id}`)
    } else if (item.trade_no) {
      line(t('Order number'), item.trade_no)
    } else {
      lines.push(
        `${index + 1}. ${t(labels[item.source_kind] ?? 'Unverified credit source')}`
      )
    }
    if (record && item.state) {
      const status =
        item.state === 'claimed' ? 'Refund being processed' : labels[item.state]
      line(t('Status'), t(status ?? 'Under review'))
    }
    if (item.credited_quota != null) {
      line(t('Credits added'), wallet(item.credited_quota))
    }
    if (item.consumed_quota != null) {
      line(t('Used wallet credit'), wallet(item.consumed_quota))
    }
    line(
      record?.cleared_at
        ? t('Quota originally frozen')
        : t('Remaining wallet credit'),
      wallet(item.clear_quota)
    )
    if (isGiftCredit(item)) {
      lines.push(t('Gift credits have no cash refund value.'))
      continue
    }
    if (redemption) {
      line(
        t('Price for the same online top-up'),
        money(redemption.online_price)
      )
    } else if (item.paid) line(t('Original payment received'), money(item.paid))
    const price = refundRegularPrice(item, language)
    if (price) {
      line(
        t('Original price'),
        t('{{amount}} per {{wallet}} in wallet credit', price)
      )
    }
    const usage = redemption ? money(redemption.regular_usage) : price?.usage
    if (usage) line(t('Usage at the regular price'), usage)
    if (item.occupied) {
      line(t('Prior refunds, fees and chargebacks'), money(item.occupied))
    }
    const net = item.refund ?? redemption?.refund
    for (const [label, value] of refundCashRows(
      t,
      language,
      {
        fee_rate_bps: refund.fee_rate_bps,
        gross_totals: item.gross_refund && [item.gross_refund],
        fee_totals: item.fee && [item.fee],
        cash_totals: net && [net],
      },
      !!record
    )) {
      line(label, net ? value : t('Unverified'))
    }
    if (item.gross_refund && item.fee && net) {
      lines.push(
        `${money(item.gross_refund)} − ${money(item.fee)} = ${money(net)}`
      )
    }
  }
  return lines.join('\n')
}

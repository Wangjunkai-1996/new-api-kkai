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
  ArrowRight,
  ArrowUpRight,
  BadgePercent,
  Check,
  ChevronDown,
  Loader2,
  Plus,
  Receipt,
  RotateCcw,
  Ticket,
} from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { toIntlLocale } from '@/i18n/languages'
import { getCurrencyDisplay } from '@/lib/currency'
import { formatQuota } from '@/lib/format'
import { cn } from '@/lib/utils'

import { PAYMENT_TYPES, resolveTopupLink } from '../constants'
import {
  formatTopupCreditAmount,
  formatWalletPaymentAmount,
  getMinTopupAmount,
  getPaymentIcon,
} from '../lib'
import { formatPaymentMoney } from '../lib/payment-flow'
import { getBonusBps } from '../lib/topup-bonus'
import type { PaymentQuote } from '../payment-flow-types'
import type {
  CreemProduct,
  PaymentMethod,
  PresetAmount,
  TopupInfo,
  WaffoPayMethod,
} from '../types'
import { CreemProductsSection } from './creem-products-section'
import { PaymentAmounts } from './payment-amounts'

interface RechargeFormCardProps {
  quote?: PaymentQuote
  bonusAnimation?: { played: boolean }
  onReplayBonus?: () => void
  availableQuota?: number
  alipayTopupBonus?: TopupInfo['alipay_topup_bonus']
  purchaseDisabled?: boolean
  topupInfo: TopupInfo | null
  presetAmounts: PresetAmount[]
  selectedPreset: number | null
  onSelectPreset: (preset: PresetAmount) => void
  topupAmount: number
  onTopupAmountChange: (amount: number) => void
  paymentAmount: number
  calculating: boolean
  paymentQuoteValid: boolean
  selectedPaymentMethod?: PaymentMethod
  selectedWaffoMethodIndex?: number | null
  onPaymentMethodSelect: (method: PaymentMethod) => void
  onPaymentSubmit: () => void
  paymentLoading: string | null
  redemptionCode: string
  onRedemptionCodeChange: (code: string) => void
  onRedeem: () => void
  redeeming: boolean
  topupLink?: string
  loading?: boolean
  creemProducts?: CreemProduct[]
  enableCreemTopup?: boolean
  onCreemProductSelect?: (product: CreemProduct) => void
  enableWaffoTopup?: boolean
  waffoPayMethods?: WaffoPayMethod[]
  waffoMinTopup?: number
  onWaffoMethodSelect?: (method: WaffoPayMethod, index: number) => void
  enableWaffoPancakeTopup?: boolean
}

export function RechargeFormCard(props: RechargeFormCardProps) {
  const { t, i18n } = useTranslation()
  const [customOpen, setCustomOpen] = useState(false)
  const customInput = useRef<HTMLInputElement>(null)
  const [localAmount, setLocalAmount] = useState('')
  const customActive = customOpen || props.selectedPreset === null

  const redemptionEnabled = props.topupInfo?.enable_redemption !== false
  const standardMethods = (props.topupInfo?.pay_methods ?? []).filter(
    (method) => {
      if (method.type === PAYMENT_TYPES.STRIPE) {
        return !!props.topupInfo?.enable_stripe_topup
      }
      if (method.type === PAYMENT_TYPES.WAFFO_PANCAKE) {
        return !!props.enableWaffoPancakeTopup
      }
      return !!props.topupInfo?.enable_online_topup
    }
  )
  if (
    props.topupInfo?.enable_stripe_topup &&
    !standardMethods.some((method) => method.type === PAYMENT_TYPES.STRIPE)
  ) {
    standardMethods.push({
      name: 'Stripe',
      type: PAYMENT_TYPES.STRIPE,
      min_topup: props.topupInfo.stripe_min_topup,
    })
  }
  if (
    props.enableWaffoPancakeTopup &&
    !standardMethods.some(
      (method) => method.type === PAYMENT_TYPES.WAFFO_PANCAKE
    )
  ) {
    standardMethods.push({
      name: 'Waffo Pancake',
      type: PAYMENT_TYPES.WAFFO_PANCAKE,
      min_topup: props.topupInfo?.waffo_pancake_min_topup,
    })
  }
  const hasWaffoMethods =
    !!props.enableWaffoTopup &&
    !!props.waffoPayMethods?.length &&
    !!props.onWaffoMethodSelect
  const minimumForMethod = (method: PaymentMethod) => {
    if (method.type === PAYMENT_TYPES.STRIPE) {
      return Math.max(
        1,
        method.min_topup || 0,
        props.topupInfo?.stripe_min_topup || 0
      )
    }
    if (method.type === PAYMENT_TYPES.WAFFO_PANCAKE) {
      return Math.max(
        1,
        method.min_topup || 0,
        props.topupInfo?.waffo_pancake_min_topup || 0
      )
    }
    return Math.max(1, method.min_topup || 0, props.topupInfo?.min_topup || 0)
  }
  const availableMinimums = standardMethods.map(minimumForMethod)
  if (hasWaffoMethods) {
    availableMinimums.push(Math.max(1, props.waffoMinTopup || 1))
  }
  const minTopup =
    availableMinimums.length > 0
      ? Math.min(...availableMinimums)
      : getMinTopupAmount(props.topupInfo)
  const hasConfigurableTopup =
    !!props.topupInfo?.enable_online_topup ||
    !!props.topupInfo?.enable_stripe_topup ||
    !!props.enableWaffoTopup ||
    !!props.enableWaffoPancakeTopup
  const hasCreem =
    !!props.enableCreemTopup &&
    !!props.creemProducts?.length &&
    !!props.onCreemProductSelect
  let methodMin = minTopup
  if (props.selectedPaymentMethod?.type === PAYMENT_TYPES.WAFFO) {
    methodMin = Math.max(1, props.waffoMinTopup || 1)
  } else if (props.selectedPaymentMethod) {
    methodMin = minimumForMethod(props.selectedPaymentMethod)
  }
  const validAmount =
    Number.isSafeInteger(props.topupAmount) && props.topupAmount >= methodMin
  const quoteReady =
    validAmount &&
    props.paymentQuoteValid &&
    !props.calculating &&
    props.paymentAmount > 0
  const payable =
    quoteReady && !props.purchaseDisabled
      ? props.quote?.payable_payment
      : undefined
  const alipaySelected =
    props.selectedPaymentMethod?.type === PAYMENT_TYPES.ALIPAY
  const alipayUnavailable = props.alipayTopupBonus?.status === 'unavailable'
  const configuredMethods = [
    ...standardMethods.map((method) => ({
      id: method.type,
      name: method.name,
      icon: getPaymentIcon(
        method.type,
        'size-4 shrink-0',
        method.icon,
        method.name
      ),
      selected: props.selectedPaymentMethod?.type === method.type,
      unavailable: method.type === PAYMENT_TYPES.ALIPAY && alipayUnavailable,
      minimum: minimumForMethod(method),
      select: () => props.onPaymentMethodSelect(method),
    })),
    ...(hasWaffoMethods ? (props.waffoPayMethods ?? []) : []).map(
      (method, index) => ({
        id: `waffo-${index}`,
        name: method.name,
        icon: method.icon ? (
          <img
            src={method.icon}
            alt=''
            className='size-4 shrink-0 object-contain'
          />
        ) : (
          getPaymentIcon(PAYMENT_TYPES.WAFFO, 'size-4 shrink-0')
        ),
        selected:
          props.selectedPaymentMethod?.type === PAYMENT_TYPES.WAFFO &&
          props.selectedWaffoMethodIndex === index,
        unavailable: false,
        minimum: Math.max(1, props.waffoMinTopup || 1),
        select: () => props.onWaffoMethodSelect?.(method, index),
      })
    ),
  ]
  const availableMethods = configuredMethods.filter(
    (method) => !method.unavailable && props.topupAmount >= method.minimum
  )
  const singleMethod =
    availableMethods.length === 1 && availableMethods[0].selected
      ? availableMethods[0]
      : undefined
  const bonusCatalog =
    alipaySelected && props.alipayTopupBonus?.status === 'active'
      ? props.alipayTopupBonus
      : undefined
  const showPriceDiscount =
    props.selectedPaymentMethod?.type !== PAYMENT_TYPES.STRIPE &&
    !(alipaySelected && (props.alipayTopupBonus || props.quote?.promotion))
  const localizedNumber = new Intl.NumberFormat(toIntlLocale(i18n.language), {
    maximumFractionDigits: 2,
  })
  const formatBonusPercent = (bps: number) => localizedNumber.format(bps / 100)
  const amountLabel = bonusCatalog
    ? t('Select base credit amount')
    : t('Select credit amount')
  const bonusPresets = props.presetAmounts.filter(
    (preset) =>
      preset.value >= methodMin && getBonusBps(preset.value, bonusCatalog) > 0
  )
  const standardPresets = props.presetAmounts.filter(
    (preset) => !bonusPresets.includes(preset)
  )
  const alipay = configuredMethods.find(
    (method) => method.id === PAYMENT_TYPES.ALIPAY
  )
  const tiers = Object.entries(bonusCatalog?.tiers_bps ?? {})
    .map(([amount, bps]) => ({ value: Number(amount), bps }))
    .filter((tier) => tier.bps > 0 && tier.value >= methodMin)
    .sort((a, b) => a.value - b.value)
  const minimumBonus = getBonusBps(methodMin, bonusCatalog)
  if (minimumBonus > 0 && tiers[0]?.value !== methodMin) {
    tiers.unshift({ value: methodMin, bps: minimumBonus })
  }
  const highestTier = tiers.reduce(
    (best, tier) => (tier.bps > best.bps ? tier : best),
    tiers[0]
  )
  const amount = validAmount ? props.topupAmount : 0
  const bonusBps = getBonusBps(amount, bonusCatalog)
  const next = tiers.find((tier) => tier.value > amount && tier.bps > bonusBps)
  const activeIndex = tiers.reduce(
    (index, tier, i) =>
      tier.value <= amount && tier.bps === bonusBps ? i : index,
    -1
  )
  const lower = tiers[activeIndex]?.value ?? 0
  const upper = tiers[activeIndex + 1]?.value
  const fraction =
    upper && bonusCatalog?.tier_selection === 'threshold'
      ? Math.min(1, (amount - lower) / (upper - lower))
      : 0
  const fill = tiers.length
    ? 100 * Math.max(0, (activeIndex + 0.5 + fraction) / tiers.length)
    : 0
  const credit = Number(props.quote?.credited_quota)
  const estimated =
    props.availableQuota !== undefined &&
    props.quote?.credited_quota &&
    quoteReady &&
    credit >= 0 &&
    Number.isSafeInteger(props.availableQuota + credit)
      ? props.availableQuota + credit
      : undefined
  const discountRate = props.topupInfo?.discount?.[props.topupAmount] ?? 1
  const hasDiscount =
    !props.quote && discountRate > 0 && discountRate < 1 && showPriceDiscount
  const quoteDiscountRate =
    props.quote && discountRate > 0 && discountRate < 1 && showPriceDiscount
      ? discountRate
      : undefined
  const originalPrice =
    quoteReady && hasDiscount
      ? props.paymentAmount / discountRate
      : props.paymentAmount
  const discount =
    quoteReady && hasDiscount
      ? Math.max(0, originalPrice - props.paymentAmount)
      : 0
  const maximumDiscount = !showPriceDiscount
    ? 0
    : Math.max(
        0,
        ...props.presetAmounts.map((preset) => {
          const rate =
            preset.discount ?? props.topupInfo?.discount?.[preset.value] ?? 1
          return rate > 0 && rate < 1 ? Math.round((1 - rate) * 100) : 0
        })
      )
  const tokenDisplay = getCurrencyDisplay().config.quotaDisplayType === 'TOKENS'
  const creditAmount = (amount: number) =>
    formatTopupCreditAmount(amount, t('Tokens'))

  const handleCustomToggle = () => {
    if (!customActive) {
      setCustomOpen(true)
      setLocalAmount('')
      props.onTopupAmountChange(0)
    }
    requestAnimationFrame(() => customInput.current?.focus())
  }

  const handleAmountChange = (value: string) => {
    setCustomOpen(true)
    setLocalAmount(value)
    const amount = /^\d+$/.test(value) ? Number(value) : 0
    props.onTopupAmountChange(Number.isSafeInteger(amount) ? amount : 0)
  }

  const selectPreset = (preset: PresetAmount) => {
    setCustomOpen(false)
    props.onSelectPreset(preset)
  }
  const chooseTier = (value: number) => {
    const target = Math.max(methodMin, value)
    const preset = props.presetAmounts.find((item) => item.value === target)
    if (preset) selectPreset(preset)
    else handleAmountChange(String(target))
  }
  const renderPreset = (preset: PresetAmount, withBonus: boolean) => {
    const selected = props.selectedPreset === preset.value && !customActive
    const presetDiscount =
      preset.discount ?? props.topupInfo?.discount?.[preset.value] ?? 1
    const bonusBps = withBonus ? getBonusBps(preset.value, bonusCatalog) : 0
    return (
      <button
        key={preset.value}
        type='button'
        aria-pressed={selected}
        onClick={() => selectPreset(preset)}
        className={cn('wallet-tier', withBonus && 'wallet-tier-bonus')}
      >
        <span className='wallet-tier-value'>
          <strong className='wallet-number'>
            {localizedNumber.format(preset.value)}
          </strong>{' '}
          <small>{tokenDisplay ? t('Tokens') : 'USD'}</small>
          {selected && (
            <Check className='wallet-tier-check' aria-hidden='true' />
          )}
        </span>
        {withBonus && (
          <span className='wallet-tier-reward'>
            {!tokenDisplay && (
              <span>
                <strong className='wallet-number'>
                  +{localizedNumber.format((preset.value * bonusBps) / 10_000)}
                </strong>{' '}
                <small>USD</small>
              </span>
            )}
            <small>
              {t('{{percent}}% bonus', {
                percent: formatBonusPercent(bonusBps),
              })}
            </small>
          </span>
        )}
        {presetDiscount > 0 && presetDiscount < 1 && showPriceDiscount && (
          <small className='text-[var(--wallet-success)]'>
            {t('{{percent}}% OFF', {
              percent: Math.round((1 - presetDiscount) * 100),
            })}
          </small>
        )}
      </button>
    )
  }

  if (props.loading) {
    return (
      <section className='flex flex-col gap-5' aria-label={t('Add Funds')}>
        <Skeleton className='h-6 w-32' />
        <div className='grid gap-6 lg:grid-cols-[minmax(0,1fr)_18rem]'>
          <div className='grid grid-cols-2 gap-2 sm:grid-cols-3'>
            {Array.from({ length: 6 }, (_, index) => (
              <Skeleton key={index} className='h-[74px] rounded-md' />
            ))}
          </div>
          <Skeleton className='h-64 rounded-md' />
        </div>
      </section>
    )
  }

  const rechargeHeading = (
    <div className='wallet-section-heading'>
      <h2 id='wallet-recharge-heading' tabIndex={-1}>
        {t('Online Top-up')}
      </h2>
      <span className='text-muted-foreground text-xs'>
        {t('For API usage')}
      </span>
    </div>
  )
  return (
    <section
      className='wallet-recharge min-w-0'
      aria-labelledby='wallet-recharge-heading'
    >
      {!hasConfigurableTopup && rechargeHeading}
      {hasConfigurableTopup && (
        <div className='wallet-checkout'>
          <div className='wallet-amounts'>
            {rechargeHeading}
            {highestTier && (
              <div className='calibration-panel'>
                <div className='flex flex-wrap items-center justify-between gap-2'>
                  <h3>
                    {t('Top-up bonus up to')}{' '}
                    <strong>{formatBonusPercent(highestTier.bps)}%</strong>
                  </h3>
                  {bonusBps > 0 && (
                    <span>
                      +{formatBonusPercent(bonusBps)}%{' '}
                      {!tokenDisplay && (
                        <>· +{creditAmount((amount * bonusBps) / 10000)}</>
                      )}
                    </span>
                  )}
                  {next && validAmount && next.value - amount <= 300 && (
                    <button
                      type='button'
                      className='calibration-next'
                      onClick={() => chooseTier(next.value)}
                    >
                      {t('Add {{amount}} for +{{percent}}%', {
                        amount: creditAmount(next.value - amount),
                        percent: formatBonusPercent(next.bps),
                      })}
                    </button>
                  )}
                </div>
                <div className='calibration-rail'>
                  <span style={{ width: `${fill}%` }} />
                  {tiers.map((tier, i) => (
                    <button
                      key={tier.value}
                      type='button'
                      data-earned={
                        (bonusCatalog?.tier_selection === 'threshold' &&
                          i < activeIndex) ||
                        undefined
                      }
                      aria-current={activeIndex === i ? 'step' : undefined}
                      onClick={() => chooseTier(tier.value)}
                    >
                      <strong>{localizedNumber.format(tier.value)}</strong>
                      <span>+{formatBonusPercent(tier.bps)}%</span>
                    </button>
                  ))}
                </div>
              </div>
            )}
            {!alipaySelected &&
              alipay &&
              props.alipayTopupBonus?.status === 'active' && (
                <button
                  className='calibration-switch'
                  type='button'
                  disabled={props.topupAmount < alipay.minimum}
                  onClick={alipay.select}
                >
                  {t('Switch to Alipay for bonus credits')}
                  {props.topupAmount < alipay.minimum && (
                    <>
                      {' '}
                      ·{' '}
                      {t('Minimum topup amount: {{amount}}', {
                        amount: creditAmount(alipay.minimum),
                      })}
                    </>
                  )}
                </button>
              )}
            {!highestTier && maximumDiscount > 0 && (
              <p className='mb-3 flex items-center gap-1.5 text-xs text-[var(--wallet-success)]'>
                <BadgePercent className='size-4' aria-hidden='true' />
                {t('Up to {{percent}}% off', { percent: maximumDiscount })}
              </p>
            )}

            <div role='group' aria-label={amountLabel}>
              {bonusPresets.length > 0 && (
                <>
                  <div className='wallet-group-heading'>
                    <h3>{t('Bonus tiers')}</h3>
                    <span>
                      {bonusCatalog?.tier_selection === 'threshold'
                        ? t('Highest eligible tier applies to the full amount')
                        : t('Bonus applies to the listed amounts')}
                    </span>
                  </div>
                  <div className='wallet-bonus-tiers'>
                    {bonusPresets.map((preset) => renderPreset(preset, true))}
                  </div>
                </>
              )}
              <div className='wallet-group-heading'>
                <h3>{t('Standard amounts')}</h3>
                <span>
                  {t('Minimum topup amount: {{amount}}', {
                    amount: creditAmount(methodMin),
                  })}
                </span>
              </div>
              <div className='wallet-standard-tiers'>
                {standardPresets.map((preset) => renderPreset(preset, false))}
                <button
                  type='button'
                  onClick={handleCustomToggle}
                  aria-pressed={customActive}
                  aria-expanded={customActive}
                  aria-controls='wallet-custom-amount'
                  className='wallet-tier wallet-tier-custom'
                >
                  <Plus aria-hidden='true' />
                  {t('Custom Amount')}
                </button>
              </div>
            </div>

            {customActive && (
              <div id='wallet-custom-amount' className='mt-3'>
                <label
                  htmlFor='topup-amount'
                  className='text-muted-foreground mb-1.5 block text-xs'
                >
                  {t('Custom Amount')}
                </label>
                <Input
                  ref={customInput}
                  id='topup-amount'
                  type='text'
                  inputMode='numeric'
                  autoComplete='off'
                  value={
                    customOpen ? localAmount : String(props.topupAmount || '')
                  }
                  onChange={(event) => handleAmountChange(event.target.value)}
                  className='h-11 rounded-[9px]'
                  aria-invalid={!validAmount}
                  aria-describedby={
                    !validAmount ? 'wallet-custom-error' : undefined
                  }
                />
                {!validAmount && (
                  <p
                    id='wallet-custom-error'
                    className='text-destructive mt-1.5 text-xs'
                    role='alert'
                  >
                    {t('Enter an amount of at least {{amount}}', {
                      amount: creditAmount(methodMin),
                    })}
                  </p>
                )}
              </div>
            )}
            <div
              className='wallet-payment-method'
              role='group'
              aria-label={t('Payment Method')}
            >
              <h3>{t('Payment Method')}</h3>
              {singleMethod && (
                <div className='wallet-method-single'>
                  {singleMethod.icon}
                  <span>{singleMethod.name}</span>
                </div>
              )}
              {!singleMethod && configuredMethods.length > 0 && (
                <div className='wallet-payment-choices'>
                  {configuredMethods.map((method) => {
                    const disabled =
                      method.unavailable || props.topupAmount < method.minimum
                    return (
                      <button
                        key={method.id}
                        type='button'
                        disabled={disabled}
                        aria-pressed={method.selected && !disabled}
                        onClick={method.select}
                        className='wallet-payment-choice'
                      >
                        {method.icon}
                        <span className='min-w-0 flex-1 break-words'>
                          <span>{method.name}</span>
                          {method.id === PAYMENT_TYPES.ALIPAY &&
                            props.alipayTopupBonus?.status === 'active' && (
                              <small className='ms-1 text-[var(--wallet-gold)]'>
                                {t('Bonus')}
                              </small>
                            )}
                          {disabled && !method.unavailable && (
                            <small className='block'>
                              {t('Minimum topup amount: {{amount}}', {
                                amount: creditAmount(method.minimum),
                              })}
                            </small>
                          )}
                        </span>
                        <span
                          className='wallet-payment-indicator'
                          aria-hidden='true'
                        />
                      </button>
                    )
                  })}
                </div>
              )}
              {availableMethods.length === 0 && (
                <p className='text-muted-foreground mt-2 text-xs' role='status'>
                  {configuredMethods.length === 0
                    ? t(
                        'No payment methods available. Please contact administrator.'
                      )
                    : t('Online top-up is currently unavailable.')}
                </p>
              )}
            </div>
          </div>

          <aside
            className='wallet-checkout-summary'
            aria-label={t('Payment Summary')}
          >
            <div className='wallet-summary-heading'>
              <Receipt
                className='text-muted-foreground size-4'
                aria-hidden='true'
              />
              <h3>{t('Payment Summary')}</h3>
              {props.onReplayBonus &&
                quoteReady &&
                !props.purchaseDisabled &&
                Number(props.quote?.promotion?.bonus_quota) > 0 && (
                  <button
                    type='button'
                    className='ms-auto inline-flex min-h-7 items-center gap-1 rounded-md border px-2 text-xs text-[var(--wallet-gold)] motion-reduce:hidden'
                    onClick={props.onReplayBonus}
                  >
                    <RotateCcw aria-hidden='true' className='size-3 shrink-0' />
                    {t('Replay bonus animation')}
                  </button>
                )}
            </div>
            {props.quote ? (
              <PaymentAmounts
                pricing={props.quote}
                variant='wallet'
                discountRate={quoteDiscountRate}
                bonusAnimation={props.bonusAnimation}
              />
            ) : (
              <div className='wallet-payment-pricing'>
                <div>
                  <span>{t('Expected credited amount')}</span>
                  <strong className='wallet-number wallet-estimated'>
                    {validAmount && !(alipaySelected && props.alipayTopupBonus)
                      ? creditAmount(props.topupAmount)
                      : '—'}
                  </strong>
                </div>
                <div className='wallet-amount-track' aria-hidden='true' />
                <div className='wallet-amount-due'>
                  <span>{t('You Pay')}</span>
                  <strong className='wallet-number' aria-live='polite'>
                    {quoteReady
                      ? formatWalletPaymentAmount(
                          props.paymentAmount,
                          props.selectedPaymentMethod?.type
                        )
                      : '—'}
                  </strong>
                </div>
                {discount > 0 && (
                  <div className='flex flex-wrap justify-between gap-2'>
                    <span>{t('You save')}</span>
                    <strong className='wallet-number'>
                      {formatWalletPaymentAmount(
                        discount,
                        props.selectedPaymentMethod?.type
                      )}
                    </strong>
                  </div>
                )}
                {hasDiscount && quoteReady && (
                  <div className='flex flex-wrap justify-between gap-2'>
                    <span>{t('Original Price')}</span>
                    <strong className='wallet-number line-through'>
                      {formatWalletPaymentAmount(
                        originalPrice,
                        props.selectedPaymentMethod?.type
                      )}
                    </strong>
                  </div>
                )}
              </div>
            )}
            {estimated !== undefined && (
              <div className='wallet-projected flex flex-wrap justify-between gap-2 border-t py-3 text-xs'>
                <span>{t('Estimated balance after top-up')}</span>
                <strong>{formatQuota(estimated)}</strong>
              </div>
            )}
            <Button
              className='wallet-submit'
              aria-label={t('Review and Pay')}
              disabled={
                props.purchaseDisabled ||
                (alipaySelected && alipayUnavailable) ||
                !quoteReady ||
                !props.selectedPaymentMethod ||
                !!props.paymentLoading
              }
              onClick={props.onPaymentSubmit}
            >
              {props.calculating || props.paymentLoading ? (
                <Loader2 className='size-4 animate-spin' aria-hidden='true' />
              ) : null}
              <span>
                {t('Review and Pay')}
                {payable &&
                  props.selectedPaymentMethod &&
                  ` · ${props.selectedPaymentMethod.name} ${formatPaymentMoney(payable, i18n.language)}`}
              </span>
              <ArrowRight className='size-4' aria-hidden='true' />
            </Button>
            {props.quote && (
              <p className='text-muted-foreground mt-3 flex items-start gap-1.5 text-[11px]'>
                <ArrowUpRight
                  className='mt-0.5 size-3.5 shrink-0'
                  aria-hidden='true'
                />
                {t(
                  'Payment opens in a new tab. Your order remains available in this wallet.'
                )}
              </p>
            )}
          </aside>
        </div>
      )}

      {hasCreem && (
        <div className={cn('mt-7', hasConfigurableTopup && 'border-t pt-6')}>
          <h3 className='mb-3.5 text-[13px] font-medium'>
            {t('Creem Payment')}
          </h3>
          <CreemProductsSection
            disabled={props.purchaseDisabled}
            products={props.creemProducts ?? []}
            onProductSelect={(product) => props.onCreemProductSelect?.(product)}
          />
        </div>
      )}

      {!hasConfigurableTopup && !hasCreem && (
        <Alert>
          <AlertDescription>
            {t('No payment methods available. Please contact administrator.')}
          </AlertDescription>
        </Alert>
      )}

      <div className='wallet-recharge-extras'>
        <div className='wallet-redemption'>
          {redemptionEnabled ? (
            <details className='group'>
              <summary className='focus-visible:ring-ring flex cursor-pointer list-none items-center justify-between gap-3 rounded-xl px-5 py-4 focus-visible:ring-2 focus-visible:outline-none [&::-webkit-details-marker]:hidden'>
                <span className='flex min-w-0 items-center gap-2.5'>
                  <Ticket
                    className='text-primary size-4 shrink-0'
                    aria-hidden='true'
                  />
                  <strong className='text-xs font-medium'>
                    {t('Redeem with a code')}
                  </strong>
                  <span className='text-muted-foreground hidden text-xs sm:inline'>
                    {t('Backup option')}
                  </span>
                </span>
                <ChevronDown
                  className='text-muted-foreground size-3.5 shrink-0 transition-transform group-open:rotate-180 motion-reduce:transition-none'
                  aria-hidden='true'
                />
              </summary>
              <div className='border-t px-5 py-4'>
                <label
                  htmlFor='redemption-code'
                  className='text-muted-foreground mb-2 block text-xs'
                >
                  {t('Redemption Code')}
                </label>
                <form
                  className='flex flex-wrap gap-2'
                  onSubmit={(event) => {
                    event.preventDefault()
                    if (props.redemptionCode.trim() && !props.redeeming) {
                      props.onRedeem()
                    }
                  }}
                >
                  <Input
                    id='redemption-code'
                    value={props.redemptionCode}
                    onChange={(event) =>
                      props.onRedemptionCodeChange(event.target.value)
                    }
                    placeholder={t('Enter your redemption code')}
                    autoComplete='off'
                    className='h-10 min-w-0 flex-1 basis-52'
                  />
                  <Button
                    type='submit'
                    variant='outline'
                    className='h-10'
                    disabled={props.redeeming || !props.redemptionCode.trim()}
                  >
                    {props.redeeming && (
                      <Loader2
                        className='size-4 animate-spin'
                        aria-hidden='true'
                      />
                    )}
                    {t('Redeem')}
                  </Button>
                </form>
                <a
                  href={resolveTopupLink(props.topupLink)}
                  target='_blank'
                  rel='noopener noreferrer'
                  className='border-primary/35 bg-primary/10 text-primary hover:bg-primary/15 focus-visible:ring-ring mt-4 inline-flex min-h-10 items-center justify-center gap-2 rounded-md border px-4 text-sm font-semibold shadow-sm transition-[transform,box-shadow,background-color] duration-200 hover:-translate-y-0.5 hover:shadow-md focus-visible:ring-2 focus-visible:outline-none motion-reduce:transition-none motion-reduce:hover:transform-none'
                >
                  <Ticket className='size-4' aria-hidden='true' />
                  {t('Buy a redemption code')}
                  <ArrowUpRight className='size-4' aria-hidden='true' />
                </a>
              </div>
            </details>
          ) : (
            <p className='text-muted-foreground px-5 py-4 text-xs'>
              {t(
                'Redemption codes are disabled until the administrator confirms compliance terms.'
              )}
            </p>
          )}
        </div>
      </div>
    </section>
  )
}

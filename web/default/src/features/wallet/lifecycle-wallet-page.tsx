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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { MembershipWalletSummary } from '@/features/membership/components/wallet-summary'
import { useSiteConfig } from '@/features/site-config'
import { useDebounce } from '@/hooks/use-debounce'

import { CampaignCheckout } from './components/campaign-checkout'
import {
  CurrentTopupOrder,
  PaymentOrderDetails,
} from './components/current-topup-order'
import { BillingHistoryDialog } from './components/dialogs/billing-history-dialog'
import { PaymentAmounts } from './components/payment-amounts'
import { RechargeFormCard } from './components/recharge-form-card'
import { SubscriptionPlansCard } from './components/subscription-plans-card'
import { WalletRequestError } from './components/wallet-request-error'
import { PAYMENT_TYPES } from './constants'
import { useRedemption } from './hooks'
import {
  useWalletPaymentFlow,
  useWalletPaymentIdentity,
} from './hooks/use-wallet-payment-flow'
import { getMinTopupAmount } from './lib'
import {
  closePaymentPlaceholder,
  hasSamePaymentTerms,
  isLocallyEnded,
  PAYMENT_BLOCK_LABELS,
  PAYMENT_STATUS_LABELS,
  preparePaymentWindow,
} from './lib/payment-flow'
import { getBonusBps } from './lib/topup-bonus'
import {
  quoteWalletPayment,
  WalletPaymentError,
  walletRequestRetryAt,
} from './payment-flow-api'
import type { PaymentQuoteRequest } from './payment-flow-types'
import type {
  PaymentMethod,
  CreemProduct,
  TopupInfo,
  WalletPageProps,
} from './types'

function paymentMinimum(method: PaymentMethod, info: TopupInfo): number {
  if (method.type === PAYMENT_TYPES.STRIPE) {
    return Math.max(1, method.min_topup ?? 0, info.stripe_min_topup ?? 0)
  }
  if (method.type === PAYMENT_TYPES.WAFFO_PANCAKE) {
    return Math.max(1, method.min_topup ?? 0, info.waffo_pancake_min_topup ?? 0)
  }
  if (method.type === PAYMENT_TYPES.WAFFO) {
    return Math.max(1, info.waffo_min_topup ?? 0)
  }
  return Math.max(1, method.min_topup ?? 0, info.min_topup ?? 0)
}
export function LifecycleWalletPage(props: WalletPageProps) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const { data: site } = useSiteConfig()
  const identity = useWalletPaymentIdentity()
  const flow = useWalletPaymentFlow(props.initialTradeNo, props.writesEnabled)
  const presetAmounts = props.presetAmounts
  const topupLoading = props.topupLoading
  const isTenant = (site?.tenant_id ?? 0) > 0
  const offer = isTenant ? undefined : props.topupInfo?.topup_campaign
  const campaign = offer?.status === 'active' ? offer : undefined
  const campaignMethods =
    props.topupInfo?.pay_methods.filter((m) =>
      campaign?.methods.includes(m.type)
    ) ?? []
  // Keep cash and whole-credit input state separate through every config switch.
  const topupInfo = useMemo(() => {
    const info = props.topupInfo
    if (!info || !offer || offer.status === 'scheduled') return info
    const pay_methods = info.pay_methods.filter((method) => {
      if (['stripe', 'waffo', 'waffo_pancake'].includes(method.type)) {
        return true
      }
      return offer.methods && !offer.methods.includes(method.type)
    })
    const enable_online_topup =
      info.enable_online_topup &&
      pay_methods.some(
        (m) => !['stripe', 'waffo', 'waffo_pancake'].includes(m.type)
      )
    return { ...info, pay_methods, enable_online_topup }
  }, [props.topupInfo, offer])
  const alipayBonus = isTenant ? undefined : topupInfo?.alipay_topup_bonus
  const paymentStatus = flow.wallet?.flow.order?.display_status
  const returnStatus = flow.returnedOrder?.display_status
  useEffect(() => {
    if (
      ![paymentStatus, returnStatus].some(
        (status) => status === 'success' || status === 'credit_review'
      )
    ) {
      return
    }
    for (const scope of [
      'balance',
      'funding-summary',
      'history',
      'usage-overview',
    ]) {
      void client.invalidateQueries({
        queryKey: ['wallet-payment', ...identity, scope],
      })
    }
  }, [client, identity, paymentStatus, returnStatus])
  const user = props.user
  const [amount, setAmount] = useState(0)
  const [bonusAnimation, setBonusAnimation] = useState<{ played: boolean }>()
  const [selectedPreset, setSelectedPreset] = useState<number | null>(null)
  const [selectedMethod, setSelectedMethod] = useState<PaymentMethod>()
  const [waffoIndex, setWaffoIndex] = useState<number | null>(null)
  const [product, setProduct] = useState<CreemProduct | null>(null)
  const [redemptionCode, setRedemptionCode] = useState('')
  const { redeeming, redeemCode } = useRedemption()
  const initialized = useRef(false)
  const methods = useMemo(() => {
    if (!topupInfo) return []
    const list = topupInfo.pay_methods.filter((method) => {
      if (method.type === PAYMENT_TYPES.STRIPE) {
        return topupInfo.enable_stripe_topup
      }
      if (method.type === PAYMENT_TYPES.WAFFO_PANCAKE) {
        return topupInfo.enable_waffo_pancake_topup
      }
      return topupInfo.enable_online_topup
    })
    if (
      topupInfo.enable_stripe_topup &&
      !list.some((method) => method.type === PAYMENT_TYPES.STRIPE)
    ) {
      list.push({ name: 'Stripe', type: PAYMENT_TYPES.STRIPE })
    }
    if (
      topupInfo.enable_waffo_pancake_topup &&
      !list.some((method) => method.type === PAYMENT_TYPES.WAFFO_PANCAKE)
    ) {
      list.push({ name: 'Waffo Pancake', type: PAYMENT_TYPES.WAFFO_PANCAKE })
    }
    return list
  }, [topupInfo])
  useEffect(() => {
    if (!topupInfo || initialized.current) return
    initialized.current = true
    const minimums = methods.map((method) => paymentMinimum(method, topupInfo))
    if (topupInfo.enable_waffo_topup && topupInfo.waffo_pay_methods?.length) {
      minimums.push(Math.max(1, topupInfo.waffo_min_topup ?? 0))
    }
    const minimum = minimums.length
      ? Math.min(...minimums)
      : getMinTopupAmount(topupInfo)
    const preset = presetAmounts.find((item) => item.value >= minimum)
    setAmount(preset?.value ?? minimum)
    setSelectedPreset(preset?.value ?? null)
  }, [topupInfo, methods, presetAmounts])
  const availableMethod = useMemo(() => {
    if (!topupInfo) return undefined
    const eligible = methods.filter(
      (method) =>
        amount >= paymentMinimum(method, topupInfo) &&
        (method.type !== PAYMENT_TYPES.ALIPAY ||
          alipayBonus?.status !== 'unavailable')
    )
    if (
      selectedMethod?.type === PAYMENT_TYPES.WAFFO &&
      topupInfo.enable_waffo_topup &&
      topupInfo.waffo_pay_methods?.[waffoIndex ?? 0] &&
      amount >= paymentMinimum(selectedMethod, topupInfo)
    ) {
      return selectedMethod
    }
    const standard =
      eligible.find((method) => method.type === selectedMethod?.type) ??
      eligible[0]
    if (standard) return standard
    const waffo = topupInfo.waffo_pay_methods?.[0]
    if (
      topupInfo.enable_waffo_topup &&
      waffo &&
      amount >= Math.max(1, topupInfo.waffo_min_topup ?? 0)
    ) {
      return { name: waffo.name, type: PAYMENT_TYPES.WAFFO, icon: waffo.icon }
    }
    return methods.find(
      (method) =>
        method.type === PAYMENT_TYPES.ALIPAY &&
        amount >= paymentMinimum(method, topupInfo)
    )
  }, [topupInfo, selectedMethod, waffoIndex, methods, amount, alipayBonus])
  const activeWaffoIndex =
    availableMethod?.type === PAYMENT_TYPES.WAFFO ? (waffoIndex ?? 0) : null
  const showingReturned = !!(
    flow.returnedOrder ||
    flow.returnedLoading ||
    flow.returnedError
  )
  const idle =
    !showingReturned && flow.wallet?.flow.phase === 'idle' && !flow.creating
  const canBuy =
    idle &&
    flow.writesReady &&
    !flow.readError &&
    flow.wallet?.can_create === true
  const selectedAlipay =
    !product && availableMethod?.type === PAYMENT_TYPES.ALIPAY
  const alipayUnavailable =
    selectedAlipay && alipayBonus?.status === 'unavailable'
  const expectedBonusBps =
    selectedAlipay && alipayBonus?.status === 'active'
      ? getBonusBps(amount, alipayBonus)
      : undefined
  const tierSelection =
    alipayBonus?.status === 'active' ? alipayBonus.tier_selection : undefined
  const quoteRequest = useMemo<PaymentQuoteRequest | null>(() => {
    if (product) {
      return {
        payment_provider: 'creem',
        payment_method: 'creem',
        product_id: product.productId,
      }
    }
    if (
      !availableMethod ||
      alipayUnavailable ||
      !topupInfo ||
      !Number.isSafeInteger(amount) ||
      amount < paymentMinimum(availableMethod, topupInfo)
    ) {
      return null
    }
    let provider = 'epay'
    if (['stripe', 'waffo', 'waffo_pancake'].includes(availableMethod.type)) {
      provider = availableMethod.type
    }
    const request: PaymentQuoteRequest = {
      payment_provider: provider,
      payment_method: availableMethod.type,
      amount: String(amount),
    }
    if (availableMethod.type === PAYMENT_TYPES.ALIPAY) {
      request.promotion_capability = 1
      if (tierSelection) request.tier_selection = tierSelection
    }
    if (provider === 'waffo') {
      const method = topupInfo.waffo_pay_methods?.[activeWaffoIndex ?? 0]
      request.waffo_pay_method_type = method?.payMethodType
      request.waffo_pay_method_name = method?.payMethodName
    }
    return request
  }, [
    product,
    availableMethod,
    amount,
    topupInfo,
    activeWaffoIndex,
    alipayUnavailable,
    tierSelection,
  ])
  const debouncedQuoteRequest = useDebounce(quoteRequest, 300)
  const quoteSettled = debouncedQuoteRequest === quoteRequest
  const quote = useQuery({
    queryKey: [
      'wallet-payment',
      ...identity,
      'quote',
      debouncedQuoteRequest,
      expectedBonusBps,
    ],
    queryFn: ({ signal }) => {
      if (!debouncedQuoteRequest) {
        throw new Error('Payment quote input unavailable')
      }
      return quoteWalletPayment(debouncedQuoteRequest, signal)
    },
    enabled: canBuy && !!debouncedQuoteRequest && quoteSettled,
    networkMode: 'always',
    retry: false,
    staleTime: (query) =>
      Math.min(
        2_147_483_646,
        Math.max(
          0,
          (query.state.data?.expires_at ?? 0) * 1000 - query.state.dataUpdatedAt
        )
      ),
    meta: { errorToast: false },
    refetchOnWindowFocus: false,
  })
  const quoteMismatch =
    quoteSettled &&
    !!quote.data &&
    expectedBonusBps !== undefined &&
    quote.data.promotion?.bonus_bps !== expectedBonusBps
  const currentQuote =
    quoteSettled && !quoteMismatch && !quote.isError ? quote.data : undefined
  const [quoteChanged, setQuoteChanged] = useState(false)
  const [refreshingQuote, setRefreshingQuote] = useState(false)
  const quoteRefreshBusy = useRef(false)
  const activeQuoteRequest = useRef(quoteRequest)
  const refreshedMismatch = useRef('')
  const refreshedRejection = useRef<unknown>(undefined)
  const refreshedUnavailable = useRef<unknown>(undefined)
  const refreshTopupInfo = props.onRefreshTopupInfo
  const { refetch: refetchQuote, error: quoteError, errorUpdatedAt } = quote
  const refreshTerms = useCallback(async () => {
    await Promise.all([
      refreshTopupInfo?.(),
      quoteRequest &&
      (walletRequestRetryAt(quoteError, errorUpdatedAt) ?? 0) <= Date.now()
        ? refetchQuote({ cancelRefetch: false })
        : undefined,
    ])
  }, [refreshTopupInfo, quoteRequest, quoteError, errorUpdatedAt, refetchQuote])
  const rejectedQuote =
    flow.operationError instanceof WalletPaymentError &&
    (flow.operationError.code === 'QUOTE_STALE' ||
      flow.operationError.code === 'QUOTE_EXPIRED')
      ? flow.operationError
      : undefined
  const channelChanged = [flow.operationError, quoteError].some(
    (error) =>
      error instanceof WalletPaymentError &&
      error.code === 'CLIENT_UPGRADE_REQUIRED'
  )
  const upgradeRequired = selectedAlipay && channelChanged
  useEffect(() => {
    if (channelChanged) void refreshTopupInfo?.()
  }, [channelChanged, refreshTopupInfo])
  const alipayQuoteUnavailable =
    selectedAlipay &&
    quoteError instanceof WalletPaymentError &&
    quoteError.status === 503 &&
    quoteError.code === 'WALLET_STATE_UNAVAILABLE'
  let quoteErrorMessage = t(
    'We could not obtain a valid payment quote. Please try again.'
  )
  if (upgradeRequired) {
    quoteErrorMessage = t(
      'This version cannot start this Alipay recharge. Refresh your wallet to continue.'
    )
  } else if (alipayUnavailable || alipayQuoteUnavailable) {
    quoteErrorMessage = t(
      'Alipay recharge is temporarily unavailable. Refresh to try again.'
    )
  } else if (quoteMismatch) {
    quoteErrorMessage = t(
      'Alipay recharge terms are being updated. Refresh to try again.'
    )
  }
  useEffect(() => {
    activeQuoteRequest.current = quoteRequest
  }, [quoteRequest])
  useEffect(() => {
    if (!quoteSettled || !canBuy) return
    if (alipayQuoteUnavailable && refreshedUnavailable.current !== quoteError) {
      refreshedUnavailable.current = quoteError
      void refreshTopupInfo?.()
    }
    if (quoteMismatch) {
      const mismatchKey = JSON.stringify([quoteRequest, expectedBonusBps])
      if (refreshedMismatch.current !== mismatchKey) {
        refreshedMismatch.current = mismatchKey
        void refreshTerms()
      }
    } else if (quote.data && !quote.isFetching) {
      refreshedMismatch.current = ''
    }
    if (rejectedQuote && refreshedRejection.current !== rejectedQuote) {
      refreshedRejection.current = rejectedQuote
      setQuoteChanged(true)
      void client.invalidateQueries({
        queryKey: ['wallet-payment', ...identity, 'campaign-quote'],
      })
      void refreshTerms()
    }
  }, [
    quoteSettled,
    canBuy,
    alipayQuoteUnavailable,
    quoteError,
    refreshTopupInfo,
    quoteMismatch,
    quoteRequest,
    expectedBonusBps,
    quote.data,
    quote.isFetching,
    rejectedQuote,
    client,
    identity,
    refreshTerms,
  ])
  useEffect(() => {
    if (
      currentQuote?.promotion &&
      !alipayBonus &&
      !isTenant &&
      refreshTopupInfo
    ) {
      void refreshTopupInfo()
    }
  }, [alipayBonus, currentQuote, isTenant, refreshTopupInfo])
  const submitPayment = async () => {
    if (
      !canBuy ||
      !currentQuote ||
      upgradeRequired ||
      quote.isFetching ||
      quoteRefreshBusy.current
    ) {
      return
    }
    setBonusAnimation(undefined)
    setQuoteChanged(false)
    if (currentQuote.expires_at > Date.now() / 1000) {
      flow.create(currentQuote)
      return
    }
    quoteRefreshBusy.current = true
    setRefreshingQuote(true)
    const target = preparePaymentWindow()
    const request = quoteRequest
    try {
      const [result] = await Promise.all([
        quote.refetch(),
        selectedAlipay ? refreshTopupInfo?.() : undefined,
      ])
      if (
        result.error ||
        !result.data ||
        result.data.expires_at <= Date.now() / 1000 ||
        activeQuoteRequest.current !== request
      ) {
        closePaymentPlaceholder(target)
        return
      }
      if (!hasSamePaymentTerms(currentQuote, result.data)) {
        closePaymentPlaceholder(target)
        setQuoteChanged(true)
        return
      }
      flow.create(result.data, target)
    } finally {
      quoteRefreshBusy.current = false
      setRefreshingQuote(false)
    }
  }
  return (
    <>
      <div className='flex flex-col gap-5'>
        {props.invalidPaymentReturn && (
          <div role='alert' className='bg-muted rounded-lg border p-4 text-sm'>
            {t(
              'We could not identify this payment return. Check Order History for the latest status.'
            )}
            <Button
              variant='link'
              onClick={() => {
                props.onHistoryOpenChange(true)
              }}
            >
              {t('Order History')}
            </Button>
          </div>
        )}
        {!!flow.operationError && !rejectedQuote && !upgradeRequired && (
          <WalletRequestError
            error={flow.operationError}
            onRetry={flow.refresh}
            retryLabel={t('Refresh')}
            message={
              !flow.wallet?.flow.order
                ? t(
                    'The request could not be confirmed. Refresh this order and try again.'
                  )
                : undefined
            }
          />
        )}
        {!!flow.readError && (
          <WalletRequestError
            error={flow.readError}
            onRetry={flow.refresh}
            message={
              !flow.wallet
                ? t(
                    'We could not restore your wallet payment state. New payments are temporarily unavailable.'
                  )
                : undefined
            }
          />
        )}
        {flow.returnedLoading && (
          <p role='status'>{t('Checking the returned payment order...')}</p>
        )}
        {!!flow.returnedError && (
          <WalletRequestError
            error={flow.returnedError}
            onRetry={flow.refreshReturned}
            message={t(
              'The request could not be confirmed. Refresh this order and try again.'
            )}
          />
        )}
        {flow.returnedOrder && (
          <section className='bg-card mx-auto w-full max-w-2xl space-y-5 rounded-xl border p-6'>
            <p className='text-muted-foreground text-sm'>
              {t('Returned payment order')}
            </p>
            <h2 className='text-2xl font-semibold'>
              {t(PAYMENT_STATUS_LABELS[flow.returnedOrder.display_status])}
            </h2>
            <PaymentOrderDetails
              order={flow.returnedOrder}
              serverTime={
                flow.returnedServerTime ?? flow.wallet?.server_time ?? 0
              }
            />
            {flow.returnedOrder.display_status === 'success' && (
              <p>
                {(flow.returnedOrder.promotion ||
                  flow.returnedOrder.campaign) &&
                !flow.returnedOrder.received_payment
                  ? t('Credits added')
                  : t('Payment received and credits added to your wallet.')}
              </p>
            )}
            <div className='flex flex-wrap gap-3'>
              {!flow.wallet?.flow.order &&
                !flow.readError &&
                flow.returnedOrder.display_status === 'pending' &&
                !isLocallyEnded(flow.returnedOrder) &&
                flow.returnedOrder.allowed_actions.includes('resume') && (
                  <Button
                    disabled={flow.busy || !flow.writesReady}
                    onClick={flow.resumeReturned}
                  >
                    {t('Continue payment')}
                  </Button>
                )}
              <Button variant='outline' onClick={flow.refreshReturned}>
                {t('Refresh')}
              </Button>
            </div>
          </section>
        )}
        {showingReturned && (
          <Button variant='outline' onClick={flow.dismissReturned}>
            {flow.wallet?.flow.order
              ? t('Return to current order')
              : t('Back to wallet')}
          </Button>
        )}
        {flow.pollingPaused &&
          (['creating', 'order', 'processing', 'review'].includes(
            flow.wallet?.flow.phase ?? ''
          ) ||
            (flow.returnedOrder &&
              !['completed', 'closed'].includes(
                flow.returnedOrder.status_group
              ))) && (
            <p role='status' className='text-muted-foreground text-sm'>
              {t(
                'Automatic checking is paused. You can check again or view this order later in history.'
              )}
            </p>
          )}
        {flow.loading && (
          <div className='bg-card rounded-lg border p-6' role='status'>
            {t('Checking your wallet payment state...')}
          </div>
        )}
        {!showingReturned && flow.wallet?.flow.order && (
          <CurrentTopupOrder
            key={flow.wallet.flow.id}
            wallet={flow.wallet}
            busy={flow.busy || !flow.writesReady}
            notice={flow.notice}
            onResume={flow.resume}
            onEnd={() => {
              if (flow.wallet?.flow.order) {
                flow.act(flow.wallet.flow.order, 'end')
              }
            }}
            onReconcile={() => {
              if (flow.wallet?.flow.order) {
                flow.act(flow.wallet.flow.order, 'reconcile')
              }
            }}
            onAcknowledge={flow.acknowledge}
            onHistory={() => {
              props.onHistoryOpenChange(true)
            }}
            onUnfinishedHistory={() => {
              props.onHistoryOpenChange(true, true)
            }}
          />
        )}
        {flow.creating && !flow.wallet?.flow.order && (
          <section
            className='bg-card mx-auto w-full max-w-2xl space-y-4 rounded-lg border p-6'
            aria-busy={flow.busy || !flow.writesReady}
            aria-live='polite'
          >
            <h2 className='text-xl font-semibold'>{t('Creating payment')}</h2>
            <p>
              {t(
                'We are verifying this order. Please do not pay again or create another order.'
              )}
            </p>
            {!flow.busy && (
              <Button disabled={!flow.writesReady} onClick={flow.retryCreate}>
                {t('Retry original request')}
              </Button>
            )}
          </section>
        )}
        {idle && (
          <>
            {!canBuy && (
              <p
                className='bg-muted rounded-lg border p-4 text-sm'
                role='status'
              >
                {t(
                  PAYMENT_BLOCK_LABELS[
                    flow.wallet?.create_block_reason_code ?? ''
                  ] ?? 'Online top-up is currently unavailable.'
                )}{' '}
                <Button
                  variant='link'
                  disabled={flow.busy}
                  onClick={flow.recoverable ? flow.retryRecovery : flow.refresh}
                >
                  {flow.recoverable
                    ? t('Restore unfinished order')
                    : t('Refresh')}
                </Button>
              </p>
            )}
            {flow.notice && !rejectedQuote && !upgradeRequired && (
              <p role='alert'>
                {t(
                  'The request could not be confirmed. Refresh this order and try again.'
                )}
              </p>
            )}
            {quoteSettled &&
              canBuy &&
              (quote.isError ||
                quoteMismatch ||
                alipayUnavailable ||
                upgradeRequired) && (
                <WalletRequestError
                  error={quoteError}
                  errorUpdatedAt={errorUpdatedAt}
                  onRetry={
                    upgradeRequired
                      ? () => window.location.reload()
                      : () => void refreshTerms()
                  }
                  retryLabel={
                    upgradeRequired || alipayUnavailable || quoteMismatch
                      ? t('Refresh')
                      : undefined
                  }
                  retryDisabled={quote.isFetching}
                  message={quoteErrorMessage}
                />
              )}
            {quoteChanged && (
              <p role='status'>
                {t(
                  'The payment quote has changed. Review the updated amounts before paying.'
                )}
              </p>
            )}
            <RechargeFormCard
              campaignCheckout={
                offer &&
                offer.status !== 'scheduled' &&
                (campaign &&
                campaignMethods.length > 0 &&
                props.topupInfo?.enable_online_topup ? (
                  <CampaignCheckout
                    key={campaign.version}
                    campaign={campaign}
                    methods={campaignMethods}
                    disabled={!canBuy || flow.busy}
                    historyOpen={props.historyOpen}
                    onPay={flow.create}
                    refresh={refreshTopupInfo}
                  />
                ) : (
                  <WalletRequestError
                    error={null}
                    message={t(
                      'We could not obtain a valid payment quote. Please try again.'
                    )}
                    onRetry={() => void refreshTopupInfo?.()}
                  />
                ))
              }
              topupInfo={topupInfo}
              presetAmounts={presetAmounts}
              selectedPreset={selectedPreset}
              onSelectPreset={(preset) => {
                setProduct(null)
                setAmount(preset.value)
                setSelectedPreset(preset.value)
                setBonusAnimation({ played: false })
              }}
              topupAmount={amount}
              onTopupAmountChange={(value) => {
                setProduct(null)
                setAmount(value)
                setSelectedPreset(null)
                setBonusAnimation(value > 0 ? { played: false } : undefined)
              }}
              paymentAmount={currentQuote ? 1 : 0}
              calculating={!quoteSettled || quote.isFetching || refreshingQuote}
              paymentQuoteValid={canBuy && !!currentQuote && !product}
              selectedPaymentMethod={availableMethod}
              selectedWaffoMethodIndex={activeWaffoIndex}
              onPaymentMethodSelect={(method) => {
                setProduct(null)
                setSelectedMethod(method)
                setWaffoIndex(null)
                setBonusAnimation({ played: false })
              }}
              onPaymentSubmit={submitPayment}
              paymentLoading={null}
              redemptionCode={redemptionCode}
              onRedemptionCodeChange={setRedemptionCode}
              onRedeem={async () => {
                if (!props.writesEnabled) return
                if (await redeemCode(redemptionCode)) {
                  setRedemptionCode('')
                  await props.onRefreshUser()
                }
              }}
              redeeming={redeeming}
              topupLink={topupInfo?.topup_link}
              loading={topupLoading}
              creemProducts={topupInfo?.creem_products}
              enableCreemTopup={topupInfo?.enable_creem_topup}
              onCreemProductSelect={(value) => {
                if (canBuy) {
                  setProduct(value)
                  setBonusAnimation(undefined)
                }
              }}
              enableWaffoTopup={topupInfo?.enable_waffo_topup}
              waffoPayMethods={topupInfo?.waffo_pay_methods}
              waffoMinTopup={topupInfo?.waffo_min_topup}
              onWaffoMethodSelect={(_, index) => {
                setProduct(null)
                setSelectedMethod({
                  name: topupInfo?.waffo_pay_methods?.[index]?.name ?? 'Waffo',
                  type: PAYMENT_TYPES.WAFFO,
                })
                setWaffoIndex(index)
                setBonusAnimation(undefined)
              }}
              enableWaffoPancakeTopup={topupInfo?.enable_waffo_pancake_topup}
              alipayTopupBonus={alipayBonus}
              membership={
                site?.tenant_id === 0 ? <MembershipWalletSummary /> : undefined
              }
              bonusAnimation={
                canBuy && !props.historyOpen && currentQuote
                  ? bonusAnimation
                  : undefined
              }
              quote={!product ? currentQuote : undefined}
              purchaseDisabled={!canBuy || upgradeRequired}
            />
            {product && (
              <section className='bg-card space-y-4 rounded-lg border p-5'>
                <h3 className='font-semibold'>{product.name}</h3>
                {currentQuote && <PaymentAmounts pricing={currentQuote} />}
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'Payment opens in a new tab. Your order remains available in this wallet.'
                  )}
                </p>
                <div className='flex gap-2'>
                  <Button
                    disabled={
                      !canBuy ||
                      !currentQuote ||
                      quote.isFetching ||
                      refreshingQuote
                    }
                    onClick={submitPayment}
                  >
                    {t('Review and Pay')}
                  </Button>
                  <Button variant='outline' onClick={() => setProduct(null)}>
                    {t('Back to edit')}
                  </Button>
                </div>
              </section>
            )}
            {site?.tenant_id === 0 && (
              <SubscriptionPlansCard
                topupInfo={topupInfo}
                userQuota={user?.quota}
                writesEnabled={props.writesEnabled}
                onPurchaseSuccess={() => {
                  void props.onRefreshUser()
                }}
              />
            )}
          </>
        )}
      </div>
      <BillingHistoryDialog
        key={`${props.historyScope ?? 'self'}:${props.historyUnfinished}`}
        unfinished={props.historyUnfinished}
        open={props.historyOpen}
        onOpenChange={props.onHistoryOpenChange}
        writesEnabled={flow.writesReady}
        scope={props.historyScope ?? 'self'}
        onWalletChange={flow.apply}
        onOrderAction={async (result, action) => {
          if (await flow.acceptOrderAction(result, action)) {
            props.onHistoryOpenChange(false)
          }
        }}
        onRestore={(tradeNo) => {
          props.onHistoryOpenChange(false)
          flow.restore(tradeNo)
        }}
      />
    </>
  )
}

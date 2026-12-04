import { useQuery } from '@tanstack/react-query'
import { nanoid } from 'nanoid'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { formatPaymentMoney } from '@/features/wallet/lib/payment-flow'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'
import { hasPermission } from '@/lib/admin-permissions'
import { getCurrentHost } from '@/lib/host-scope'
import {
  getServerErrorMessage,
  getServerErrorStatus,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { isUserDeleted } from '../constants'
import { refundRegularPrice, refundWalletValue } from '../refund-amounts'
import {
  confirmRefund,
  listRefunds,
  loadRefund,
  quoteRefund,
  refundReasonDigest,
  validRefundReason,
  type RefundCase,
  type RefundItem,
  type RefundListFilter,
  type RefundQuote,
} from '../refund-api'
import {
  customerRefundExplanation,
  isGiftCredit,
  refundCashRows,
} from '../refund-explanation'
import type { User } from '../types'
import { RefundCommandForm } from './refund-command-form'
import { useUsers } from './users-provider'

const unlinkedBalance =
  'The wallet records do not link this balance to a verified payment, gift or balance adjustment.'

const labels: Record<string, string> = {
  preparing: 'Preparing',
  processing: 'Processing',
  refunded: 'Refunded',
  partially_refunded: 'Partially refunded',
  cancelled: 'Cancelled',
  pending: 'Pending',
  claimed: 'Claimed',
  unknown: 'Under review',
  attached: 'Wallet refund hold',
  cleared: 'Cleared',
  released: 'Released',
  complete: 'Completed',
  none: 'None',
  finance_review: 'Under review',
  unpaid: 'Unpaid',
  wallet: 'Wallet',
  sales: 'Sales orders',
  review: 'Under review',
  topup: 'Top-up',
  signup: 'Sign-up reward',
  signup_invited: 'Sign-up reward',
  checkin: 'Daily Check-in',
  invitation: 'Referral rewards',
  invitation_reward: 'Referral rewards',
  gift: 'Gift credit',
  gift_redemption: 'Gift redemption credit',
  AMBIGUOUS_PAYMENT: 'Conflicting payment receipts',
  FUNDING_HISTORY_UNVERIFIED:
    'The wallet records do not establish how the remaining balance is split between top-ups.',
  LEGACY_USAGE_UNVERIFIED:
    'The hourly usage totals do not confirm how much was charged to this wallet. The refund for each top-up cannot be calculated.',
  FUNDING_TERMS_MISSING: 'Missing original price',
  FUNDING_CHANGE_UNCLASSIFIED: unlinkedBalance,
  FUNDING_CAPTURE_DISABLED: 'Wallet tracking is unavailable',
  FUNDING_CAPTURE_MISSING: 'Wallet tracking is unavailable',
  PENDING_BATCH_WRITES: 'Pending balance updates',
  FUNDING_SOURCES_MISMATCH: 'Wallet balance differs from its sources',
  BILLING_IN_FLIGHT: 'Unsettled usage',
  FUNDING_EVIDENCE_MISSING: unlinkedBalance,
  UNKNOWN_PAYMENT: 'Unverified payment',
  MISSING_BASE_PRICE: 'Missing original price',
  UNATTRIBUTED_QUOTA: unlinkedBalance,
  OPEN_CHARGE: 'Unsettled usage',
  REFUND_IN_FLIGHT: 'A previous refund is under review',
  REBATE_UNCERTAIN: 'Rebate under review',
}
function RefundLine({
  item,
  reconciled = false,
  amountUnknown = false,
  feeRate,
  historical,
}: {
  item: RefundItem
  reconciled?: boolean
  amountUnknown?: boolean
  feeRate?: number
  historical?: boolean
}) {
  const { t, i18n } = useTranslation()
  const knownGift = isGiftCredit(item)
  const usedUpPayment =
    reconciled &&
    item.refund?.amount_minor === '0' &&
    item.occupied?.amount_minor === '0' &&
    !!item.paid &&
    item.paid.amount_minor !== '0' &&
    !!item.consumed_quota &&
    item.consumed_quota !== '0'
  const regularPrice = refundRegularPrice(item, i18n.language)
  const redemption = item.source_kind === 'redemption' || !!item.redemption_id
  const estimate =
    item.source_kind === 'redemption' ? item.redemption_estimate : null
  const source = redemption
    ? t('Credit from a redemption code')
    : t(labels[item.source_kind] ?? 'Unverified credit source')
  const paid = item.paid
    ? formatPaymentMoney(item.paid, i18n.language)
    : t('Unverified')
  let cash = t('Unverified')
  if (knownGift && !item.refund) cash = t('No refundable cash')
  else if (!amountUnknown && item.refund) {
    cash = formatPaymentMoney(item.refund, i18n.language)
  }
  const cashRows = refundCashRows(
    t,
    i18n.language,
    {
      fee_rate_bps: feeRate,
      gross_totals: item.gross_refund && [item.gross_refund],
      fee_totals: item.fee && [item.fee],
      cash_totals: item.refund && [item.refund],
    },
    historical
  )
  const cashLabel = cashRows.at(-1)?.[0] ?? t('Cash refund')
  const wallet = (value: string | null | undefined) =>
    refundWalletValue(value, i18n.language)
  return (
    <details className='min-w-0 rounded-md border p-3'>
      <summary className='cursor-pointer break-words'>
        {redemption ? source : item.trade_no || source}
        {item.redemption_id && ` · #${item.redemption_id}`}
        {estimate ? (
          <span className='mt-1 block text-sm'>
            {cashLabel} ·{' '}
            {amountUnknown
              ? t('Unverified')
              : formatPaymentMoney(estimate.refund, i18n.language)}
            <span className='block'>
              {t('Price for the same online top-up')} ·{' '}
              {formatPaymentMoney(estimate.online_price, i18n.language)}
              {' · '}
              {t('Usage at the regular price')} ·{' '}
              {formatPaymentMoney(estimate.regular_usage, i18n.language)}
            </span>
          </span>
        ) : (
          <span className='mt-1 block text-sm'>
            {cashLabel} · {cash}
          </span>
        )}
        {!amountUnknown &&
          cashRows.slice(0, -1).map(([label, amount]) => (
            <span key={label} className='mt-1 block text-sm'>
              {label} · {amount}
            </span>
          ))}
        {!redemption && (item.paid || item.source_kind === 'topup') && (
          <span className='mt-1 block text-sm'>
            {t('Original payment received')} · {paid}
          </span>
        )}
        {item.redemption_id && (
          <span className='mt-1 block text-sm'>
            {item.credited_quota != null && (
              <>
                {t('Credits added')} · {wallet(item.credited_quota)} ·{' '}
              </>
            )}
            {t('Used wallet credit')} · {wallet(item.consumed_quota)}
          </span>
        )}
        {redemption && !estimate && (
          <span className='text-muted-foreground mt-1 block text-sm'>
            {t('A refund price is not yet available for this redemption.')}
          </span>
        )}
        {usedUpPayment && (
          <span className='text-muted-foreground mt-1 block text-sm'>
            {t('Usage priced at the original rate has used up this payment.')}
          </span>
        )}
        {item.state === 'unknown' && (
          <span className='mt-1 block text-sm' role='status'>
            {t('Payment is being verified. Do not pay again.')}
          </span>
        )}
      </summary>
      <dl className='mt-2 grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)] gap-2 break-all'>
        {[
          [t('Source'), source],
          ...(!redemption
            ? [
                [
                  t('Usage at the original price'),
                  regularPrice?.usage ??
                    (item.paid && item.consumed_quota === '0'
                      ? formatPaymentMoney(
                          { ...item.paid, amount_minor: '0' },
                          i18n.language
                        )
                      : undefined),
                ],
              ]
            : []),
          [t('Used wallet credit'), wallet(item.consumed_quota)],
          [t('Remaining wallet credit'), wallet(item.clear_quota)],
          ...(!redemption
            ? [
                [
                  t('Original price'),
                  regularPrice &&
                    t('{{amount}} per {{wallet}} in wallet credit', {
                      amount: regularPrice.amount,
                      wallet: regularPrice.wallet,
                    }),
                ],
                [
                  t('Prior refunds, fees and chargebacks'),
                  formatPaymentMoney(item.occupied ?? null, i18n.language),
                ],
                [t('Payment provider'), item.provider],
                [t('Transaction ID'), item.transaction_id],
                [t('Merchant account'), item.provider_account],
                [t('Environment'), item.environment],
                [
                  t('Rebate status'),
                  item.rebate_kind &&
                    t(labels[item.rebate_kind] ?? 'Under review'),
                ],
                [t('Original rebate'), wallet(item.eligible_quota)],
                [t('Rebate to recover'), wallet(item.held_quota)],
                [t('Rebate waived'), wallet(item.waived_quota)],
              ]
            : []),
          [t('Status'), item.state && t(labels[item.state] ?? item.state)],
          [t('Claimed by'), item.claimed_by],
          [t('Evidence reference'), item.evidence_ref],
        ].map(([label, value]) => (
          <div className='contents' key={label}>
            <dt>{label}</dt>
            <dd>{value || '—'}</dd>
          </div>
        ))}
      </dl>
    </details>
  )
}
function CopyRefundExplanation({
  refund,
  disabled = false,
}: {
  refund: RefundCase | RefundQuote
  disabled?: boolean
}) {
  const { t, i18n } = useTranslation()
  const { copyToClipboard } = useCopyToClipboard()
  return (
    <Button
      type='button'
      variant='outline'
      size='sm'
      disabled={disabled}
      onClick={() =>
        void copyToClipboard(
          customerRefundExplanation(t, i18n.language, refund, labels)
        )
      }
    >
      {t('Copy refund explanation')}
    </Button>
  )
}
function walletHistoryBlocker(quote?: RefundQuote) {
  return quote?.blockers?.find(
    (blocker) =>
      !blocker.top_up_id &&
      ['FUNDING_HISTORY_UNVERIFIED', 'LEGACY_USAGE_UNVERIFIED'].includes(
        blocker.code
      )
  )
}
function QuoteAmounts({ quote }: { quote: RefundQuote }) {
  const { t, i18n } = useTranslation()
  const historyBlocker = walletHistoryBlocker(quote)
  const walletBalance =
    quote.wallet_balance_quota ??
    (historyBlocker ? quote.clear_quota : undefined)
  const blocked = !!quote.blockers?.length
  const unavailableCash = historyBlocker
    ? t(labels[historyBlocker.code])
    : t('Unverified')
  const cash = refundCashRows(t, i18n.language, quote)
  const wallet = (value: string | undefined) =>
    refundWalletValue(value, i18n.language)
  return (
    <div className='space-y-1'>
      {cash.map(([label, value], index) => {
        const net = index === cash.length - 1
        const unavailable = net ? unavailableCash : t('Unverified')
        return (
          <p key={label}>
            {net ? <strong>{label}</strong> : label} ·{' '}
            {blocked ? unavailable : value}
          </p>
        )
      })}
      {walletBalance != null && (
        <p>
          {t('Wallet credit balance')} ·{' '}
          {refundWalletValue(walletBalance, i18n.language, true)}
        </p>
      )}
      <p>
        {t('Wallet credits to freeze')} ·{' '}
        {wallet(quote.confirmable ? quote.clear_quota : '0')}
        {quote.confirmable ? ` → ${wallet('0')}` : ''}
      </p>
      <p>
        {t('Rebate to recover')} ·{' '}
        {blocked ? t('Unverified') : wallet(quote.rebate_summary?.held_quota)} ·{' '}
        {t('Rebate waived')} ·{' '}
        {blocked ? t('Unverified') : wallet(quote.rebate_summary?.waived_quota)}
      </p>
    </div>
  )
}

export function RefundDialog({ user }: { user: User }) {
  const { t, i18n } = useTranslation()
  const {
    newRefundEnabled,
    requestVerification,
    verificationActive,
    setOpen,
    triggerRefresh,
  } = useUsers()
  useSystemConfigStore((state) => state.config.currency)
  const actor = useAuthStore((s) => s.auth.user)
  const sid = useAuthStore((s) => s.auth.session?.sid)
  const userDeleted = isUserDeleted(user)
  const canQuote = newRefundEnabled && !userDeleted
  const canManage =
    !userDeleted && hasPermission(actor, 'wallet_refund', 'manage')
  const canSettle =
    !userDeleted && hasPermission(actor, 'wallet_refund', 'settle')
  const [filter, setFilter] = useState<RefundListFilter>({
    p: 1,
    page_size: 10,
  })
  const [refundId, setRefundId] = useState('')
  const [tab, setTab] = useState<'quote' | 'history'>('quote')
  const [reason, setReason] = useState('')
  const retryOperation = useRef<{
    key: string
    digest: string
    reason: string
  } | null>(null)
  const [before, setBefore] = useState<RefundQuote>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const pending = useRef(false)
  const recoveryStorageKey = JSON.stringify([
    'wallet-refund-confirmation',
    getCurrentHost(),
    actor?.id,
    sid,
    user.id,
  ])
  // Only the opaque operation identifier survives navigation. Financial fields and proof stay in memory.
  const [uncertain, setUncertain] = useState(() => {
    try {
      return sessionStorage.getItem(recoveryStorageKey) ?? ''
    } catch {
      return ''
    }
  })
  const rememberOperation = (key: string) => {
    setUncertain(key)
    try {
      if (key) sessionStorage.setItem(recoveryStorageKey, key)
      else sessionStorage.removeItem(recoveryStorageKey)
    } catch {
      /* Same-page recovery remains available when storage is disabled. */
    }
  }
  const [deadline, setDeadline] = useState(() => Date.now() / 1000)
  const prefix = ['wallet-refund', getCurrentHost(), actor?.id, sid, user.id]
  const history = useQuery({
    queryKey: [...prefix, 'history', filter],
    queryFn: ({ signal }) => listRefunds(user.id, filter, signal),
    retry: false,
    gcTime: 0,
  })
  const active = history.data?.items?.find((row) =>
    ['preparing', 'processing'].includes(row.state)
  )
  const showQuote = canQuote && tab === 'quote'
  const selected = refundId || (showQuote ? active?.refund_id : '') || ''
  const detail = useQuery({
    queryKey: [...prefix, 'case', selected],
    queryFn: ({ signal }) => loadRefund(user.id, selected, signal),
    enabled: !!selected,
    gcTime: 0,
    retry: false,
    refetchInterval: (query) =>
      ['preparing', 'processing'].includes(query.state.data?.state ?? '')
        ? 10000
        : false,
  })
  const quote = useQuery({
    queryKey: [...prefix, 'quote'],
    queryFn: ({ signal }) => quoteRefund(user.id, signal),
    enabled: showQuote && !selected && history.isSuccess && !uncertain,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
  })
  const q = quote.data
  const historicalBlockers = new Map(
    q?.historical_orders?.map((order) => [
      order.top_up_id,
      order.blockers ?? [],
    ])
  )
  const unknownSources =
    q?.items?.filter((item) => item.source_kind === 'unknown') ?? []
  const redemptionExplainsUnknown =
    unknownSources.length > 0 &&
    unknownSources.every((item) => item.redemption_id)
  const historyBlocker = walletHistoryBlocker(q)
  const otherBlockers = q?.blockers?.filter((blocker) => {
    if (blocker === historyBlocker) return false
    if (
      blocker.code === 'FUNDING_EVIDENCE_MISSING' &&
      redemptionExplainsUnknown
    ) {
      return false
    }
    return (
      !blocker.top_up_id ||
      !historicalBlockers.get(blocker.top_up_id)?.includes(blocker.code)
    )
  })
  const record = detail.data
  const close = () => setOpen(null)
  const failures = [history.error, detail.error, showQuote && quote.error]
  const denied = failures.some(
    (e) => e && [403, 404].includes(getServerErrorStatus(e) ?? 0)
  )
  const expired = q ? q.expires_at <= deadline : true
  useEffect(() => {
    if (!q?.expires_at) return
    const timer = window.setTimeout(
      () => setDeadline(q.expires_at),
      Math.max(0, q.expires_at * 1000 - Date.now())
    )
    return () => window.clearTimeout(timer)
  }, [q])
  const refreshCase = async () => {
    await Promise.all([
      history.refetch(),
      ...(selected ? [detail.refetch()] : []),
    ])
    triggerRefresh()
  }
  const recover = async (key: string) => {
    const list = await listRefunds(user.id, { operation_key: key })
    const found = list.items?.[0]
    if (found) {
      setRefundId(found.refund_id)
      rememberOperation('')
      setError('')
      await history.refetch()
      triggerRefresh()
    }
    return !!found
  }
  const confirm = async () => {
    if (
      !showQuote ||
      !canManage ||
      !q ||
      !q.confirmable ||
      expired ||
      q.expires_at <= Date.now() / 1000 ||
      !validRefundReason(reason) ||
      pending.current ||
      uncertain
    ) {
      return
    }
    pending.current = true
    setBusy(true)
    setError('')
    const existing = retryOperation.current
    const key =
      existing &&
      existing.digest === q.quote_digest &&
      existing.reason === reason
        ? existing.key
        : nanoid()
    retryOperation.current = { key, digest: q.quote_digest, reason }
    let submitted = false
    try {
      const proof = await requestVerification({
        scope: 'admin.user.refund',
        context: {
          user_id: user.id,
          quote_digest: q.quote_digest,
          reason_digest: await refundReasonDigest(reason),
        },
        title: t('Confirm wallet refund'),
      })
      if (!proof) return
      submitted = true
      rememberOperation(key)
      const result = await confirmRefund(
        user.id,
        q,
        reason,
        key,
        proof.proof_token
      )
      retryOperation.current = null
      rememberOperation('')
      setRefundId(result.refund_id)
      await history.refetch()
      triggerRefresh()
    } catch (e) {
      const status = getServerErrorStatus(e)
      if (submitted && status && status >= 400 && status < 500) {
        rememberOperation('')
      }
      if (status === 403 || status === 404) {
        close()
        return
      }
      setError(getServerErrorMessage(e, t('Refund could not be confirmed')))
      if (submitted && (!status || status >= 500)) {
        rememberOperation(key)
        await recover(key).catch(() => false)
      }
      if (status === 409) {
        setBefore(q)
        await Promise.all([history.refetch(), quote.refetch()])
      }
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  return (
    <Sheet
      open={!verificationActive}
      onOpenChange={(v) => {
        if (!v && !verificationActive && !busy) close()
      }}
    >
      <SheetContent className='w-full gap-4 overflow-y-auto sm:max-w-2xl'>
        <SheetHeader>
          <SheetTitle>
            {t('Wallet refund')} · {user.username}
          </SheetTitle>
          <SheetDescription>
            {t('Review the wallet balance and refund details.')}
          </SheetDescription>
        </SheetHeader>
        <div className='space-y-4 px-4 pb-6'>
          {denied ? (
            <p role='alert'>{t('Forbidden')}</p>
          ) : (
            <>
              <div className='flex flex-wrap gap-2'>
                {canQuote && (
                  <Button
                    variant={showQuote ? 'default' : 'outline'}
                    onClick={() => {
                      setTab('quote')
                      setRefundId('')
                      setFilter({ p: 1, page_size: 10 })
                    }}
                  >
                    {t('Refund quote')}
                  </Button>
                )}
                <Button
                  variant={showQuote ? 'outline' : 'default'}
                  onClick={() => {
                    setTab('history')
                    setRefundId('')
                  }}
                >
                  {t('Refund history')}
                </Button>
                <Button variant='outline' onClick={() => void refreshCase()}>
                  {t('Refresh')}
                </Button>
              </div>
              {error && <p role='alert'>{error}</p>}
              {failures.some(Boolean) && (
                <p role='alert'>
                  {getServerErrorMessage(
                    failures.find(Boolean),
                    t('Failed to load data')
                  )}{' '}
                  <Button
                    variant='link'
                    onClick={() =>
                      void Promise.all([
                        history.refetch(),
                        ...(selected ? [detail.refetch()] : []),
                        ...(showQuote && !selected && !uncertain
                          ? [quote.refetch()]
                          : []),
                      ])
                    }
                  >
                    {t('Retry')}
                  </Button>
                </p>
              )}
              {uncertain && (
                <p role='status'>
                  {t('Refund confirmation is under review.')}{' '}
                  <Button
                    variant='outline'
                    onClick={() =>
                      void recover(uncertain)
                        .then((found) => {
                          if (!found && !busy) {
                            retryOperation.current = {
                              key: uncertain,
                              digest: q?.quote_digest ?? '',
                              reason,
                            }
                            rememberOperation('')
                            setBefore(q)
                            if (showQuote) void quote.refetch()
                          }
                        })
                        .catch((e) => setError(getServerErrorMessage(e)))
                    }
                  >
                    {t('Check result')}
                  </Button>
                </p>
              )}
              {selected && record && (
                <section className='space-y-3 break-words'>
                  <h3 className='font-semibold'>
                    {record.refund_id} ·{' '}
                    {t(labels[record.state] ?? 'Under review')}
                  </h3>
                  <p>
                    {record.cleared_at
                      ? t('Quota originally frozen')
                      : t('Wallet balance has not been cleared')}{' '}
                    · {refundWalletValue(record.clear_quota, i18n.language)}
                  </p>
                  {refundCashRows(t, i18n.language, record, true).map(
                    ([label, value]) => (
                      <p key={label}>
                        {label} · {value}
                      </p>
                    )
                  )}
                  <p>
                    {t('Refunded')} ·{' '}
                    {record.paid_totals
                      ?.map((m) => formatPaymentMoney(m, i18n.language))
                      .join(' / ') || '—'}
                  </p>
                  <p>
                    {t('Reason')} · {record.reason}
                  </p>
                  <p>
                    {t('Rebate status')} ·{' '}
                    {record.rebate_sync
                      ? t(labels[record.rebate_sync] ?? 'Under review')
                      : '—'}{' '}
                    · {t('Invoice status')} ·{' '}
                    {record.invoice_state
                      ? t(labels[record.invoice_state] ?? 'Under review')
                      : '—'}
                  </p>
                  <CopyRefundExplanation
                    refund={record}
                    disabled={detail.isFetching || !!detail.error}
                  />
                  {record.items?.map((item, index) => (
                    <div key={item.item_id || index} className='space-y-2'>
                      <RefundLine
                        item={item}
                        feeRate={record.fee_rate_bps}
                        historical
                      />
                      {(canSettle ||
                        (canManage &&
                          item.allowed_actions.includes('mark-paid'))) && (
                        <RefundCommandForm
                          userId={user.id}
                          record={record}
                          canSettle={canSettle}
                          item={item}
                          onDone={refreshCase}
                        />
                      )}
                    </div>
                  ))}
                  {canManage &&
                    record.state === 'preparing' &&
                    !record.cleared_at &&
                    record.allowed_actions.includes('cancel-prepare') && (
                      <RefundCommandForm
                        userId={user.id}
                        record={record}
                        onDone={refreshCase}
                      />
                    )}
                </section>
              )}
              {!selected && !showQuote && (
                <>
                  <form
                    className='grid gap-2 sm:grid-cols-2'
                    onSubmit={(e) => {
                      e.preventDefault()
                      const d = new FormData(e.currentTarget)
                      setFilter({
                        p: 1,
                        page_size: 10,
                        refund_id: String(d.get('refund_id') || ''),
                        trade_no: String(d.get('trade_no') || ''),
                        state: String(d.get('state') || ''),
                      })
                    }}
                  >
                    <label>
                      {t('Refund ID')}
                      <Input name='refund_id' />
                    </label>
                    <label>
                      {t('Order number')}
                      <Input name='trade_no' />
                    </label>
                    <label>
                      {t('Status')}
                      <select
                        className='w-full rounded-md border p-2'
                        name='state'
                      >
                        <option value=''>{t('All')}</option>
                        {[
                          'preparing',
                          'processing',
                          'refunded',
                          'partially_refunded',
                          'cancelled',
                        ].map((v) => (
                          <option key={v} value={v}>
                            {t(labels[v])}
                          </option>
                        ))}
                      </select>
                    </label>
                    <Button type='submit'>{t('Search')}</Button>
                  </form>
                  {history.data?.items?.map((r) => (
                    <Button
                      key={r.refund_id}
                      variant='outline'
                      className='max-w-full break-all whitespace-normal'
                      onClick={() => setRefundId(r.refund_id)}
                    >
                      {r.refund_id} · {t(labels[r.state] ?? 'Under review')}
                    </Button>
                  ))}
                  {history.isSuccess && !history.data.items?.length && (
                    <p>{t('No records')}</p>
                  )}
                  <div className='flex gap-2'>
                    <Button
                      variant='outline'
                      disabled={(filter.p ?? 1) <= 1}
                      onClick={() =>
                        setFilter({ ...filter, p: (filter.p ?? 1) - 1 })
                      }
                    >
                      {t('Previous')}
                    </Button>
                    <Button
                      variant='outline'
                      disabled={
                        (filter.p ?? 1) * 10 >= (history.data?.total ?? 0)
                      }
                      onClick={() =>
                        setFilter({ ...filter, p: (filter.p ?? 1) + 1 })
                      }
                    >
                      {t('Next')}
                    </Button>
                  </div>
                </>
              )}
              {showQuote && !selected && !uncertain && q && (
                <>
                  <QuoteAmounts quote={q} />
                  <CopyRefundExplanation
                    refund={q}
                    disabled={
                      !!q.blockers?.length ||
                      expired ||
                      quote.isFetching ||
                      !!quote.error
                    }
                  />
                  {before && (
                    <details open>
                      <summary>{t('Previous quote')}</summary>
                      <QuoteAmounts quote={before} />
                      {before.items?.map((i, k) => (
                        <RefundLine
                          key={
                            i.item_id ||
                            [i.source_kind, i.top_up_id, k].join('-')
                          }
                          item={i}
                          feeRate={before.fee_rate_bps}
                          amountUnknown={before.blockers?.some(
                            (b) => !b.top_up_id || b.top_up_id === i.top_up_id
                          )}
                        />
                      ))}
                    </details>
                  )}
                  {q.items?.map((item, index) => (
                    <RefundLine
                      key={item.item_id || index}
                      item={item}
                      feeRate={q.fee_rate_bps}
                      reconciled={!q.blockers?.length}
                      amountUnknown={q.blockers?.some(
                        (b) => !b.top_up_id || b.top_up_id === item.top_up_id
                      )}
                    />
                  ))}
                  {!!q.historical_orders?.length && (
                    <section className='space-y-2'>
                      <h3 className='font-semibold'>
                        {t('Historical top-up reconciliation')}
                      </h3>
                      <ul className='space-y-2'>
                        {q.historical_orders.map((order) => (
                          <li
                            key={order.top_up_id}
                            className='space-y-2 rounded-md border p-3'
                          >
                            <p className='font-medium break-all'>
                              {t('Order number')} ·{' '}
                              {order.trade_no || order.top_up_id}
                            </p>
                            <dl className='grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1'>
                              <dt>{t('Original payment received')}</dt>
                              <dd>
                                {order.paid
                                  ? formatPaymentMoney(
                                      order.paid,
                                      i18n.language
                                    )
                                  : t('Unverified')}
                              </dd>
                              <dt>{t('Credits added')}</dt>
                              <dd>
                                {order.credited_quota != null
                                  ? refundWalletValue(
                                      order.credited_quota,
                                      i18n.language
                                    )
                                  : t('Unverified')}
                              </dd>
                            </dl>
                            {order.blockers?.map((code) => (
                              <p
                                key={code}
                                className='text-muted-foreground text-sm'
                              >
                                {t(labels[code] ?? 'Under review')}
                              </p>
                            ))}
                            {canSettle &&
                              order.blockers?.includes('UNKNOWN_PAYMENT') && (
                                <RefundCommandForm
                                  userId={user.id}
                                  topUpID={order.top_up_id}
                                  tradeNo={order.trade_no}
                                  historicalPayment
                                  onDone={async () => {
                                    await quote.refetch()
                                  }}
                                />
                              )}
                          </li>
                        ))}
                      </ul>
                    </section>
                  )}
                  {otherBlockers?.map((b, index) => (
                    <div
                      className='space-y-2 rounded-md border p-3'
                      key={[b.code, b.top_up_id, index].join('-')}
                    >
                      <p>
                        {t(labels[b.code] ?? 'Under review')}{' '}
                        {b.top_up_id && (
                          <span>
                            {t('Order number')} · {b.trade_no || b.top_up_id}
                          </span>
                        )}
                      </p>
                      {canSettle &&
                        b.top_up_id &&
                        ['UNKNOWN_PAYMENT', 'REFUND_IN_FLIGHT'].includes(
                          b.code
                        ) && (
                          <RefundCommandForm
                            userId={user.id}
                            topUpID={b.top_up_id ?? undefined}
                            historicalPayment={b.code === 'UNKNOWN_PAYMENT'}
                            tradeNo={b.trade_no}
                            onDone={async () => {
                              await quote.refetch()
                            }}
                          />
                        )}
                    </div>
                  ))}
                  {!q.confirmable && !q.blockers?.length && (
                    <p role='status'>{t('No refundable cash')}</p>
                  )}
                  {canManage && q.confirmable && (
                    <p className='text-muted-foreground text-sm'>
                      {t('Confirmation freezes the displayed wallet credits.')}
                    </p>
                  )}
                  {canManage && (
                    <label className='block'>
                      {t('Refund reason')}
                      <textarea
                        className='block w-full rounded-md border p-2'
                        value={reason}
                        onChange={(e) => setReason(e.target.value)}
                      />
                    </label>
                  )}

                  <div className='flex flex-wrap gap-2'>
                    {canManage && (
                      <Button
                        disabled={
                          !canManage ||
                          !q.confirmable ||
                          expired ||
                          !validRefundReason(reason) ||
                          busy ||
                          quote.isFetching ||
                          !!quote.error
                        }
                        onClick={() => void confirm()}
                      >
                        {t('Confirm wallet refund')}
                      </Button>
                    )}

                    <Button
                      variant='outline'
                      disabled={busy || quote.isFetching}
                      onClick={() => {
                        setBefore(q)
                        void quote.refetch()
                      }}
                    >
                      {t('Recalculate')}
                    </Button>
                  </div>
                  {q.confirmable && expired && (
                    <p role='status'>{t('Quote expired')}</p>
                  )}
                </>
              )}
              {(history.isLoading || detail.isLoading || quote.isLoading) && (
                <p role='status'>{t('Loading...')}</p>
              )}
            </>
          )}
        </div>
      </SheetContent>
    </Sheet>
  )
}

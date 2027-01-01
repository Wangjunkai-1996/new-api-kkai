import {
  ArrowRight,
  ArrowUpRight,
  CheckCircle2,
  Info,
  Plus,
  Receipt,
  Ticket,
} from 'lucide-react'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'

import { useCampaignQuote } from '../hooks/use-campaign-quote'
import { getPaymentIcon } from '../lib'
import {
  campaignCredit,
  campaignDate,
  formatYuan,
  parseYuan,
  type ActiveCampaign,
} from '../lib/campaign'
import type { PaymentQuote } from '../payment-flow-types'
import type { PaymentMethod } from '../types'
import { CampaignArt, CampaignCoupon } from './campaign-art'
import { playCampaignCoupon } from './campaign-motion'
import { WalletRequestError } from './wallet-request-error'

import '@/styles/wallet-campaign.css'

interface Props {
  campaign: ActiveCampaign
  methods: PaymentMethod[]
  disabled: boolean
  historyOpen: boolean
  onPay: (quote: PaymentQuote) => void
  refresh?: () => Promise<unknown>
}

function CampaignDeadline(props: { campaign: ActiveCampaign }) {
  const { t, i18n } = useTranslation()
  const { ends_at: end, server_time: now } = props.campaign
  const [remaining, setRemaining] = useState(end - now)
  useEffect(() => {
    const target = Date.now() + (end - now) * 1000
    const tick = () =>
      setRemaining(Math.max(0, Math.ceil((target - Date.now()) / 1000)))
    tick()
    if (end - now > 86400) return
    const timer = setInterval(tick, 1000)
    return () => clearInterval(timer)
  }, [end, now])
  if (remaining > 86400) {
    return t('Ends {{date}}', {
      date: campaignDate(end - 1, toIntlLocale(i18n.language)),
    })
  }
  const time = [
    Math.floor(remaining / 3600),
    Math.floor(remaining / 60) % 60,
    remaining % 60,
  ]
    .map((value) => String(value).padStart(2, '0'))
    .join(':')
  return t('{{time}} left', { time })
}

export function CampaignCheckout(props: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.language)
  const c = props.campaign
  const year = new Date((c.starts_at + 28800) * 1000).getUTCFullYear()
  const newYear = c.name === '元旦充值特惠'
  const title = newYear ? t('New Year top-up sale') : c.name
  const rate = t('{{rate}}% of regular price', { rate: c.rate_bps / 100 })
  const [selected, setSelected] = useState<number | null>(
    () =>
      c.presets.find((p) => p.paid_minor === 8500)?.paid_minor ??
      c.presets[0].paid_minor
  )
  const [custom, setCustom] = useState('')
  const [methodType, setMethodType] = useState(c.methods[0])
  const method =
    props.methods.find((m) => m.type === methodType) ?? props.methods[0]
  const [rules, setRules] = useState(false)
  const [review, setReview] = useState<PaymentQuote>()
  const [selection, setSelection] = useState(0)
  const played = useRef(0)
  const input = useRef<HTMLInputElement>(null)
  const scene = useRef<HTMLDivElement>(null)
  const panel = useRef<HTMLElement>(null)
  const minor = selected ?? parseYuan(custom)
  let error = ''
  if (minor === null && custom.trim()) {
    error = t('Enter a CNY amount with up to two decimal places.')
  } else if (minor !== null && minor < c.min_minor) {
    error = t('Minimum payment is {{amount}}.', {
      amount: formatYuan(c.min_minor),
    })
  } else if (minor !== null && minor > c.max_minor) {
    error = t('Maximum payment is {{amount}}.', {
      amount: formatYuan(c.max_minor),
    })
  }
  const valid = minor !== null && !error && !!method
  const {
    ready,
    quote: q,
    expires,
    refetch,
    error: quoteError,
    errorUpdatedAt,
    fetching,
  } = useCampaignQuote(
    c,
    method?.type,
    valid && !props.disabled ? minor : null,
    props.refresh
  )
  const active = q?.campaign
  if (review && review !== q) {
    setReview(undefined)
  }
  const credit = q?.credit_display
  const amount = credit ? campaignCredit(credit.amount, locale) : '—'
  const saving = active ? formatYuan(active.saved_minor) : '—'
  const due = q?.payable_payment
    ? formatYuan(q.payable_payment.amount_minor)
    : '—'
  const unit = credit?.unit ?? c.presets[0].credit.unit
  useLayoutEffect(() => {
    if (
      !active ||
      !scene.current ||
      !panel.current ||
      played.current === selection ||
      rules ||
      review ||
      props.historyOpen
    ) {
      return
    }
    played.current = selection
    return playCampaignCoupon(scene.current, panel.current)
  }, [selection, active, rules, review, props.historyOpen])
  const openCustom = () => {
    setSelected(null)
    requestAnimationFrame(() => input.current?.focus())
  }
  const confirm = (step: 'review' | 'pay') => {
    if (!q || !active || props.disabled) return
    if (Date.now() >= expires) {
      setReview(undefined)
      void refetch()
      void props.refresh?.()
      return
    }
    if (step === 'review') {
      setReview(q)
      return
    }
    if (review !== q) return
    setReview(undefined)
    props.onPay(q)
  }
  const tick = (
    <CheckCircle2
      fill='currentColor'
      stroke='var(--wallet-tile)'
      className='tick'
      aria-hidden
    />
  )
  const paymentLabel = t('Pay {{amount}} with {{method}}', {
    amount: due,
    method: method?.name,
  })
  const minimum = formatYuan(c.min_minor, true)
  const date = campaignDate(c.ends_at - 1, locale)
  const fee = q?.refund_terms?.fee_rate_bps
  return (
    <div className='wallet-campaign'>
      <div className='checkout'>
        <div className='left'>
          <div className='campaign'>
            <div className='deal'>
              <h3 className='deal-title'>
                {title}
                <span className='rate'>
                  <b>{c.rate_bps / 100}</b>
                  <span>{t('% of list price')}</span>
                </span>
              </h3>
              <p>
                {t('{{method}} from {{amount}}', {
                  method: method?.name,
                  amount: minimum,
                })}
                <span>·</span>
                <CampaignDeadline campaign={c} />
              </p>
              <button
                type='button'
                className='rules'
                onClick={() => setRules(true)}
                aria-haspopup='dialog'
              >
                {t('Offer rules')}
                <ArrowUpRight aria-hidden />
              </button>
            </div>
            <CampaignArt year={year} newYear={newYear} />
          </div>
          <div>
            <div className='group-title'>
              <h3 id='campaign-amount'>{t('Choose payment amount')}</h3>
              <span className='minimum'>
                {t('CNY · Minimum {{amount}}', {
                  amount: formatYuan(c.min_minor),
                })}
              </span>
              <span className='termsUnit'>
                {t('Pay CNY · Receive {{unit}}', { unit })}
              </span>
            </div>
            <div
              className='choices'
              role='group'
              aria-labelledby='campaign-amount'
            >
              {c.presets.map((p) => {
                const value = campaignCredit(p.credit.amount, locale)
                const cash = formatYuan(p.paid_minor, true)
                return (
                  <button
                    type='button'
                    className='choice'
                    key={p.paid_minor}
                    aria-pressed={selected === p.paid_minor}
                    aria-label={t('Pay {{cash}}, receive {{credit}}', {
                      cash,
                      credit: `${value} ${p.credit.unit}`,
                    })}
                    onClick={() => {
                      setCustom('')
                      setSelected(p.paid_minor)
                      setSelection((v) => v + 1)
                    }}
                  >
                    <span className='money'>
                      <span>¥</span>
                      {cash.slice(1)}
                    </span>
                    <span className='subline'>
                      <i className='not-italic'>{t('Receive')}</i>
                      <b>{value}</b> {p.credit.unit}
                    </span>
                    {tick}
                  </button>
                )
              })}
              <button
                type='button'
                className='extras mobile'
                onClick={openCustom}
                aria-controls='campaign-cash'
                aria-pressed={selected === null}
              >
                <Plus aria-hidden />
                {t('Custom amount')}
                {tick}
              </button>
            </div>
          </div>
          <div className={selected === null ? 'entry editing' : 'entry'}>
            <div className='custom-wrap'>
              <button
                type='button'
                className='extras desktop'
                onClick={openCustom}
                aria-controls='campaign-cash'
                aria-pressed={selected === null}
              >
                <Plus aria-hidden />
                {t('Custom amount')}
              </button>
              <label className='field'>
                <strong>¥</strong>
                <input
                  id='campaign-cash'
                  ref={input}
                  type='text'
                  inputMode='decimal'
                  autoComplete='off'
                  aria-label={t('Custom payment in CNY')}
                  aria-invalid={!!error}
                  aria-describedby='campaign-error'
                  placeholder={t('Enter an amount from {{amount}}', {
                    amount: minimum,
                  })}
                  value={custom}
                  onChange={(e) => {
                    setSelected(null)
                    setCustom(e.target.value)
                    setSelection((v) => v + 1)
                  }}
                  onBlur={() => {
                    if (selected === null && minor !== null && !error) {
                      setCustom((minor / 100).toFixed(2))
                    }
                  }}
                />
                <small>CNY</small>
              </label>
            </div>
            <p
              className='alert'
              id='campaign-error'
              hidden={!error}
              role='alert'
            >
              {error}
            </p>
          </div>
        </div>
        <aside
          className='payment-panel'
          ref={panel}
          aria-label={t('Payment details')}
        >
          <div
            className='offerprice'
            aria-live='polite'
            aria-atomic='true'
            aria-busy={valid && !props.disabled && (!ready || fetching)}
          >
            <h3 className='summary-title'>
              <Receipt aria-hidden />
              {t('Payment details')}
            </h3>
            <p className='totalTxt'>{t('Expected credited amount')}</p>
            <p className='balance'>
              <strong
                className={`wc-credits number${amount.length >= 8 ? ' long' : ''}`}
              >
                {amount}
              </strong>
              <span>{unit}</span>
            </p>
            <div className='line'>
              {t('Original Price')}
              <del>{active ? formatYuan(active.regular_minor) : '—'}</del>
            </div>
            <div className='discount'>
              <div className='flag'>
                <Ticket aria-hidden />
                {newYear ? t('New Year offer') : title} · {rate}
              </div>
              <div>
                <span>{t('Save now')}</span>
                <strong className='wc-saving'>{saving}</strong>
              </div>
            </div>
          </div>
          <div className='cash'>
            {t('Actual payment')}
            <strong className='number'>{due}</strong>
          </div>
          <div className='methods'>
            {t('Payment Method')}
            <span className='cash-label'>
              {getPaymentIcon(method?.type, 'size-[18px]', method?.icon)}
              {props.methods.length > 1 ? (
                <select
                  aria-label={t('Payment Method')}
                  value={method.type}
                  onChange={(e) => setMethodType(e.target.value)}
                >
                  {props.methods.map((m) => (
                    <option key={m.type} value={m.type}>
                      {m.name}
                    </option>
                  ))}
                </select>
              ) : (
                method?.name
              )}
            </span>
          </div>
          {ready && !!quoteError && (
            <WalletRequestError
              error={quoteError}
              errorUpdatedAt={errorUpdatedAt}
              message={t(
                'We could not obtain a valid payment quote. Please try again.'
              )}
              onRetry={() => {
                void props.refresh?.()
                void refetch()
              }}
            />
          )}
          <button
            type='button'
            className='cta'
            disabled={!active}
            aria-haspopup='dialog'
            onClick={() => confirm('review')}
          >
            {active ? paymentLabel : t('Review and Pay')}
            <ArrowRight aria-hidden />
          </button>
          {!!fee && (
            <p className='policy'>
              <Info aria-hidden />
              {t(
                'Refunds deduct usage at regular price and a {{rate}}% fee on the remainder.',
                { rate: fee / 100 }
              )}
            </p>
          )}
        </aside>
      </div>
      <Dialog
        open={rules}
        onOpenChange={setRules}
        title={title}
        description={`${year} · ${campaignDate(c.starts_at, locale)} – ${
          date
        } (UTC+8)`}
      >
        <ul className='list-disc space-y-3 ps-5 text-sm'>
          <li>
            {t('Pay at least {{amount}} via {{methods}}. No limit on uses.', {
              amount: minimum,
              methods: props.methods.map((m) => m.name).join(' / '),
            })}
          </li>
          <li>
            {rate} ·{' '}
            {t('Regular {{regular}} CNY, now {{price}} CNY per USD credit.', {
              regular: c.regular_unit,
              price: c.unit_price,
            })}
          </li>
          <li>
            {t(
              'Cannot be combined with regular discounts or bonuses. Excludes codes and memberships.'
            )}
          </li>
          <li>
            {t(
              'Existing orders keep their price until their payment deadline.'
            )}
          </li>
        </ul>
      </Dialog>
      <Dialog
        open={!!review && review === q}
        onOpenChange={(open) => {
          if (!open) setReview(undefined)
        }}
        title={t('Review and Pay')}
        description={t(
          'Payment opens in a new tab. Your order remains available in this wallet.'
        )}
        contentClassName='sm:max-w-md'
        footer={
          <>
            <Button variant='outline' onClick={() => setReview(undefined)}>
              {t('Back to edit')}
            </Button>
            <Button
              disabled={!active || review !== q}
              onClick={() => confirm('pay')}
            >
              {paymentLabel}
            </Button>
          </>
        }
      >
        <div className='space-y-3 text-sm'>
          <p>
            {title} · {rate}
          </p>
          <p className='flex justify-between gap-3'>
            {t('Expected credited amount')}
            <strong className='break-all'>
              {credit?.amount} {unit}
            </strong>
          </p>
          <p className='flex justify-between'>
            {t('You save')}
            <strong>{saving}</strong>
          </p>
          <p className='flex justify-between'>
            {t('Actual payment')}
            <strong>{due}</strong>
          </p>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Cannot be combined with regular discounts or bonuses. Excludes codes and memberships.'
            )}
          </p>
          {!!fee && (
            <p className='text-muted-foreground text-xs'>
              {t(
                'Refunds deduct usage at regular price and a {{rate}}% fee on the remainder.',
                { rate: fee / 100 }
              )}
            </p>
          )}
        </div>
      </Dialog>
      {createPortal(
        <CampaignCoupon
          year={year}
          saving={saving}
          rate={
            locale?.startsWith('zh') ? rate : `${String(c.rate_bps / 100)}%`
          }
          sceneRef={scene}
        />,
        document.body
      )}
    </div>
  )
}

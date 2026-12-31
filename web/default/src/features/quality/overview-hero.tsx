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
import { Link } from '@tanstack/react-router'
import {
  ArrowRight,
  CalendarClock,
  ChevronUp,
  CircleCheck,
  Clock3,
  Crown,
  Layers,
  ShieldCheck,
  Wallet,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { amount, beijing, receiptDate } from './format'
import { GuardianShield } from './guardian-shield'
import type { OverviewCard } from './overview-state'
import { useAmountsHidden } from './receipt-preferences'
import type { Overview, OverviewReceipt } from './schema'

export function OverviewAmount(props: {
  value: string | number | null
  positive?: boolean
  animate?: boolean
}) {
  const { t } = useTranslation()
  if (useAmountsHidden()) return <bdi className='qo-num'>••••</bdi>
  const positive =
    props.positive && /^[0-9]*[1-9][0-9]*$/.test(String(props.value))
  const value =
    (positive ? '+' : '') + amount(props.value, t('Pending verification'))
  if (!props.animate) return <bdi className='qo-num'>{value}</bdi>
  let cursor = 0
  return (
    <bdi className='qo-num'>
      <span className='sr-only'>{value}</span>
      <span aria-hidden>
        {Array.from(value, (char) => {
          const position = cursor++
          if (!/\p{Nd}/u.test(char)) return char
          return (
            <span
              key={position}
              className='qo-digit'
              style={{ animationDelay: `${position * 46}ms` }}
            >
              {char}
            </span>
          )
        })}
      </span>
    </bdi>
  )
}

function Destinations(props: { receipt: OverviewReceipt }) {
  const { t } = useTranslation()
  const labels = [
    ['wallet', Wallet, t('Wallet')],
    ['membership', Crown, t('Membership quota')],
    ['subscription', Layers, t('Subscription')],
  ] as const
  return labels.map(([key, Icon, label]) => {
    const value = props.receipt.destinations[key]
    if (value === '0') return null
    return (
      <span key={key}>
        <Icon aria-hidden size={16} />
        {label}
        <OverviewAmount value={value} positive />
      </span>
    )
  })
}

type HeroCard = Extract<OverviewCard, { kind: 'watch' | 'paid' | 'pending' }>
export function ReceiptHero(props: {
  card: HeroCard
  overview: Overview
  detailsId: string
  expanded: boolean
  onExpand: () => void
  onEvidence: () => void
  onConfirm: () => void
  onRules: () => void
  confirming: boolean
  groupsVisible: boolean
  motion: 'entry' | 'settling' | 'static'
}) {
  const { t, i18n } = useTranslation()
  const card = props.card
  const paid = card.kind === 'paid' ? card.receipt : undefined
  const pending = card.kind === 'pending' ? card.pending : undefined
  const count = paid?.credited_count ?? pending?.pending_count
  const quota = paid?.credited_quota ?? pending?.pending_quota
  const paused = props.overview.settlement_paused
  const day = pending?.day ?? paid?.day
  const date = day && receiptDate(day, i18n?.language)
  const Indicator = paid ? CircleCheck : Clock3
  const Arrow = props.expanded ? ChevronUp : ArrowRight
  let heading = t('GPT protection is active')
  let explanation = t(
    'Eligible GPT requests sent during confirmed degradation in protected groups receive a full refund of the actual charge.'
  )
  let schedule = t('Settlement starts at {{time}} the next day', {
    time: props.overview.settlement_time,
  })
  if (pending) {
    heading = t('Degradation confirmed, awaiting settlement')
    explanation = t(
      '{{count}} GPT requests on {{date}} qualify for a refund.',
      { count, date }
    )
    const due = beijing(pending.due_at_ms)
    schedule =
      pending.due_at_ms <= props.overview.as_of_ms
        ? t('Settlement in progress')
        : t('Starting {{time}}', { time: due.slice(5, 16).replace('-', '/') })
  }
  if (paused) schedule = t('Daily settlement is paused')
  if (paid) {
    heading = t('GPT refund credited')
    explanation = t('{{count}} GPT requests in this credit', { count })
    if (date) {
      explanation = t('{{count}} GPT requests on {{date}}', { count, date })
    }
  }
  const action = props.expanded
    ? t('Collapse details')
    : t('View {{count}} requests', { count })
  return (
    <article
      className='qo-hero'
      data-shield={card.kind}
      data-motion={props.motion}
      aria-label={heading}
    >
      <GuardianShield />
      <div className='qo-copy'>
        <h3>
          {card.kind === 'watch' ? (
            <ShieldCheck aria-hidden size={20} />
          ) : (
            <Indicator aria-hidden size={20} />
          )}
          {heading}
          {paid && (
            <small className='qo-time'>
              {beijing(paid.last_credited_at_ms).slice(5, 16).replace('-', '/')}
            </small>
          )}
        </h3>
        <div className='qo-headline'>
          {pending && <small>{t('Estimated refund')}</small>}
          {quota !== undefined ? (
            <>
              <OverviewAmount
                value={quota}
                positive={!!paid}
                animate={props.motion !== 'static'}
              />
              <small>{t('Account credits')}</small>
            </>
          ) : (
            <strong>{t('Automatic full refunds for eligible requests')}</strong>
          )}
        </div>
        <p className='qo-explanation'>
          {explanation}
          {paid && (
            <span className='qo-result'>
              {' '}
              {paid.full_refund
                ? t('were automatically refunded in full.')
                : t('were automatically refunded.')}
            </span>
          )}
        </p>
        <div className='qo-flow'>
          {paid ? (
            <Destinations receipt={paid} />
          ) : (
            <>
              <span>
                {pending ? (
                  <CalendarClock size={16} aria-hidden />
                ) : (
                  <Clock3 size={15} aria-hidden />
                )}
                {schedule}
              </span>
              <span>
                {pending && !paused
                  ? t('Beijing time · No application needed')
                  : t('No application needed')}
              </span>
            </>
          )}
        </div>
        <div className='qo-buttons'>
          {card.kind === 'watch' && props.groupsVisible && (
            <Link
              className='qo-primary'
              to='/group-status'
              search={{ quality: 'covered' }}
            >
              {t('View checks')}
              <ArrowRight size={16} aria-hidden />
            </Link>
          )}
          {card.kind === 'watch' && (
            <button
              type='button'
              aria-haspopup='dialog'
              onClick={props.onRules}
            >
              {t('About protection')}
            </button>
          )}
          {card.kind !== 'watch' && (
            <button
              className='qo-primary'
              type='button'
              aria-expanded={props.expanded}
              aria-controls={props.detailsId}
              onClick={props.onExpand}
            >
              {action}
              <Arrow size={16} aria-hidden />
            </button>
          )}
          {pending && (
            <button type='button' onClick={props.onEvidence}>
              {t('View degradation period')}
            </button>
          )}
          {paid && (
            <button
              type='button'
              onClick={props.onConfirm}
              disabled={props.confirming}
            >
              {t('Got it!')}
            </button>
          )}
        </div>
      </div>
    </article>
  )
}

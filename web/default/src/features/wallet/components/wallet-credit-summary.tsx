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
import { Gift } from 'lucide-react'
import { useId, useLayoutEffect, useMemo, useRef } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'

import '@/styles/wallet-bonus.css'

import type { PaymentPricing } from '../payment-flow-types'

const POP_MS = 460
const FLIGHT_MS = 370
const COUNT_MS = 410
const SETTLE = 'cubic-bezier(.21,.74,.32,1)'

type WalletCreditSummaryProps = {
  pricing: PaymentPricing
  bonusAnimation?: { played: boolean }
  expiresAt?: number
}

export function WalletCreditSummary(props: WalletCreditSummaryProps) {
  const { t, i18n } = useTranslation()
  const { bonusAnimation, expiresAt, pricing } = props
  const total = pricing.credit_display
  const base = pricing.promotion?.base_credit_display ?? total
  const gift = pricing.promotion?.bonus_credit_display
  const bps = pricing.promotion?.bonus_bps ?? 0
  const baseAmount = Number(base?.amount)
  const giftAmount = Number(gift?.amount)
  const totalAmount = Number(total?.amount)
  const locale = toIntlLocale(i18n.language)
  const hasBonus =
    bps > 0 &&
    giftAmount > 0 &&
    totalAmount > 0 &&
    total?.unit === base?.unit &&
    total?.unit === gift?.unit &&
    [baseAmount, giftAmount, totalAmount].every(Number.isFinite)
  const amountPrecision = Math.min(
    20,
    Math.max(
      total?.amount.split('.')[1]?.length ?? 0,
      base?.amount.split('.')[1]?.length ?? 0,
      gift?.amount.split('.')[1]?.length ?? 0
    )
  )
  const formatAmount = useMemo(
    () =>
      new Intl.NumberFormat(locale, {
        minimumFractionDigits:
          total?.unit === 'USD' ? Math.min(2, amountPrecision) : 0,
        maximumFractionDigits: amountPrecision,
      }),
    [locale, amountPrecision, total?.unit]
  )
  // Intl can format decimal strings without first rounding them to a Number.
  const formatDecimal = formatAmount.format as (
    value: number | string
  ) => string
  const unit = total?.unit === 'TOKENS' ? t('Tokens') : total?.unit
  const formattedTotal = total ? formatDecimal(total.amount) : '—'
  const formattedBase = base ? formatDecimal(base.amount) : '—'
  const formattedGift = gift ? formatDecimal(gift.amount) : '—'
  const percent = new Intl.NumberFormat(locale, {
    style: 'percent',
    maximumFractionDigits: 2,
  }).format(bps / 10_000)
  const trailId = useId()
  const trailRef = useRef<SVGPathElement>(null)
  const creditRef = useRef<HTMLElement>(null)
  const rowRef = useRef<HTMLDivElement>(null)
  const sceneRef = useRef<HTMLDivElement>(null)
  const ticketRef = useRef<HTMLDivElement>(null)
  const barRef = useRef<HTMLSpanElement>(null)

  useLayoutEffect(() => {
    const credit = creditRef.current
    const scene = sceneRef.current
    const ticket = ticketRef.current
    const trail = trailRef.current
    const row = rowRef.current
    const bar = barRef.current
    if (!credit) return
    credit.textContent = formattedTotal
    if (!scene || !ticket || !row || !bar) return
    if (!hasBonus || !bonusAnimation || bonusAnimation.played) return
    if (expiresAt !== undefined && expiresAt * 1000 <= Date.now()) return
    if (typeof credit.animate !== 'function') return

    const motion = window.matchMedia('(prefers-reduced-motion: reduce)')
    const summary = credit.closest('.wallet-checkout-summary')
    const rail = summary
      ?.closest('.wallet-checkout')
      ?.querySelector('.calibration-rail [aria-current]')
    let frame = 0
    const effects: Animation[] = []
    const play = (
      target: Element,
      keys: Keyframe[],
      options: KeyframeAnimationOptions
    ) => {
      const effect = target.animate(keys, options)
      effects.push(effect)
      return effect
    }
    const finish = () => {
      cancelAnimationFrame(frame)
      for (const effect of effects) {
        effect.onfinish = null
        effect.cancel()
      }
      scene.hidden = true
      summary?.classList.remove('wallet-fusing')
      rail?.classList.remove('calibration-pulse')
      trail?.removeAttribute('d')
      credit.textContent = formattedTotal
      ticket.style.transform = ''
      ticket.style.opacity = ''
    }
    motion.addEventListener('change', finish)

    if (!motion.matches) {
      credit.textContent = formattedBase
    }
    frame = requestAnimationFrame(() => {
      bonusAnimation.played = true
      if (motion.matches) {
        credit.textContent = formattedTotal
        return
      }

      const viewport = window.visualViewport
      const x =
        (viewport?.offsetLeft ?? 0) + (viewport?.width ?? innerWidth) / 2
      const y =
        (viewport?.offsetTop ?? 0) + (viewport?.height ?? innerHeight) / 2
      scene.style.setProperty('--ticket-x', `${x}px`)
      scene.style.setProperty('--ticket-y', `${y}px`)
      scene.hidden = false
      rail?.classList.add('calibration-pulse')
      const show = play(
        ticket,
        [
          {
            opacity: 0,
            transform:
              'perspective(900px) translateY(36px) rotateX(36deg) rotateY(-19deg) rotateZ(-9deg) scale(.5)',
          },
          {
            opacity: 1,
            transform:
              'perspective(900px) translateY(-6px) rotateX(-7deg) rotateY(4deg) rotateZ(2deg) scale(1.06)',
            offset: 0.31,
          },
          { opacity: 1, transform: 'scale(1)', offset: 0.58 },
          { opacity: 1, transform: 'scale(1)' },
        ],
        { duration: POP_MS, fill: 'both', easing: SETTLE }
      )
      play(
        bar.parentElement ?? bar,
        [{ transform: 'scaleX(0)' }, { transform: 'scaleX(1)' }],
        {
          duration: 300,
          delay: POP_MS + FLIGHT_MS,
          fill: 'backwards',
          easing: 'ease-out',
        }
      )
      show.onfinish = () => {
        const initialTarget = credit.getBoundingClientRect()
        const visibleTop = viewport?.offsetTop ?? 0
        const visibleBottom = visibleTop + (viewport?.height ?? innerHeight)
        if (
          initialTarget.top < visibleTop ||
          initialTarget.bottom > visibleBottom
        ) {
          credit.scrollIntoView({
            block: 'center',
            inline: 'nearest',
            behavior: 'smooth',
          })
        }
        const arc = Math.min(
          64,
          Math.max(
            28,
            Math.hypot(initialTarget.x - x, initialTarget.y - y) * 0.22
          )
        )
        show.cancel()
        const flightStarted = performance.now()
        const fly = (now: number) => {
          const time = Math.max(
            0,
            Math.min(1, (now - flightStarted) / FLIGHT_MS)
          )
          const progress = time * time * (3 - 2 * time)
          const target = credit.getBoundingClientRect()
          const dx = target.left + target.width / 2 - x
          const dy = target.top + target.height / 2 - y
          const lift = 4 * progress * (1 - progress)
          const tx = dx * progress
          const ty = dy * progress - arc * lift
          const bank =
            Math.atan2(dy - 4 * arc * (1 - 2 * progress), Math.abs(dx)) *
            14 *
            lift
          ticket.style.transform = `perspective(900px) translate(${tx}px, ${ty}px) rotateZ(${bank}deg) rotateY(${-26 * lift}deg) scale(${1 - 0.78 * progress})`
          // The partial quadratic uses the first control point of the split curve.
          trail?.setAttribute(
            'd',
            `M ${x} ${y} Q ${x + tx / 2} ${y + (dy / 2 - 2 * arc) * progress} ${x + tx} ${y + ty}`
          )
          ticket.style.opacity = String(1 - 0.65 * progress ** 4)
          if (time < 1) {
            frame = requestAnimationFrame(fly)
            return
          }

          scene.hidden = true
          summary?.classList.add('wallet-fusing')
          play(row, [{ backgroundColor: 'var(--wallet-bonus-pulse)' }, {}], {
            duration: COUNT_MS,
          })
          play(
            credit,
            [
              {
                color: 'var(--wallet-bonus-ink)',
                textShadow: '0 0 17px #efb7628c',
                transform: 'scale(1.08)',
              },
              { transform: 'scale(1)', offset: 0.3 },
              { transform: 'scale(1)' },
            ],
            { duration: COUNT_MS + 100, easing: 'ease-out' }
          )
          const countStarted = now
          const step = 10 ** Math.min(amountPrecision, 8)
          const count = (tick: number) => {
            const progress = Math.max(
              0,
              Math.min(1, (tick - countStarted) / COUNT_MS)
            )
            const current =
              progress === 1
                ? formattedTotal
                : formatAmount.format(
                    Math.min(
                      totalAmount,
                      baseAmount +
                        Math.floor(
                          giftAmount * step * (1 - (1 - progress) ** 4)
                        ) /
                          step
                    )
                  )
            if (credit.textContent !== current) credit.textContent = current
            if (progress < 1) frame = requestAnimationFrame(count)
            else {
              summary?.classList.remove('wallet-fusing')
              rail?.classList.remove('calibration-pulse')
            }
          }
          frame = requestAnimationFrame(count)
        }
        frame = requestAnimationFrame(fly)
      }
    })
    return () => {
      motion.removeEventListener('change', finish)
      finish()
    }
  }, [
    bonusAnimation,
    hasBonus,
    baseAmount,
    giftAmount,
    totalAmount,
    formattedBase,
    formattedTotal,
    formatAmount,
    amountPrecision,
    expiresAt,
  ])

  return (
    <div className='wallet-credit-summary'>
      <span className='text-muted-foreground text-xs'>
        {t('Expected credited amount')}
      </span>
      <div className='wallet-estimated' aria-hidden='true'>
        <strong ref={creditRef} className='wallet-number' data-wallet-credit>
          {formattedTotal}
        </strong>
        {unit && <small>{unit}</small>}
        {hasBonus && (
          <span
            className='wallet-absorb'
            data-bonus={`+${formattedGift} ${unit}`}
          />
        )}
      </div>
      <span className='wallet-credit-result sr-only' role='status'>
        {total ? `${formattedTotal} ${unit}` : t('Not available')}
      </span>
      <div className='wallet-amount-track' aria-hidden='true'>
        <span
          ref={barRef}
          style={{
            width: hasBonus ? `${(100 * giftAmount) / totalAmount}%` : 0,
          }}
        />
      </div>
      {Number.isFinite(baseAmount) && (
        <div className='wallet-credit-base'>
          <span>{t('Base credits')}</span>
          <span>
            {formattedBase} {unit}
          </span>
        </div>
      )}
      {hasBonus && (
        <div className='wallet-credit-bonus-row' ref={rowRef}>
          <span>
            <Gift size={14} aria-hidden='true' />
            {t('Bonus for this top-up')} <small>({percent})</small>
          </span>
          <span>
            <strong className='wallet-number'>+{formattedGift}</strong> {unit}
          </span>
        </div>
      )}
      {hasBonus &&
        typeof document !== 'undefined' &&
        createPortal(
          <div
            className='wallet-bonus-scene'
            ref={sceneRef}
            hidden
            aria-hidden='true'
          >
            <div className='wallet-bonus-light' />
            <svg className='absolute inset-0 size-full'>
              <defs>
                <linearGradient id={trailId}>
                  <stop stopColor='#ffd988' stopOpacity='0' />
                  <stop offset='1' stopColor='#fff0be' />
                </linearGradient>
              </defs>
              <path
                ref={trailRef}
                stroke={`url(#${trailId})`}
                fill='none'
                strokeWidth='2.5'
                strokeLinecap='round'
              />
            </svg>
            <div className='wallet-bonus-ticket' ref={ticketRef}>
              <div className='wallet-bonus-face'>
                <div className='wallet-bonus-copy'>
                  <span>{t('Top-up bonus')}</span>
                  <div>
                    <strong
                      className='wallet-number'
                      data-wallet-ticket-value
                      style={{
                        fontSize: `min(${Math.min(65, 285 / (formattedGift.length + 1))}px, 17vw)`,
                      }}
                    >
                      +{formattedGift}
                    </strong>
                    <small>{unit}</small>
                  </div>
                </div>
                <div className='wallet-bonus-stub'>
                  <span>+{percent}</span>
                  <small>{t('Bonus')}</small>
                </div>
                <div className='wallet-bonus-reflection' />
              </div>
              <span className='wallet-bonus-glint' />
            </div>
          </div>,
          document.body
        )}
    </div>
  )
}

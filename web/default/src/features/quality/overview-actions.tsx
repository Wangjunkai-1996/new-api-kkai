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
import { ArrowRight, BookOpen, Eye, EyeOff, ShieldCheck } from 'lucide-react'
import { lazy, Suspense, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useReceiptPreferences } from './receipt-preferences'
import type { Overview } from './schema'

const ReceiptSheet = lazy(() =>
  import('./receipt-sheet').then((m) => ({ default: m.ReceiptSheet }))
)

export function OverviewActions(props: { onRules: () => void }) {
  const { t } = useTranslation()
  const preferences = useReceiptPreferences()
  const label = preferences.amountsHidden
    ? t('Show refund amounts')
    : t('Hide refund amounts')
  const EyeIcon = preferences.amountsHidden ? EyeOff : Eye
  return (
    <div className='qo-actions'>
      <button
        type='button'
        aria-label={label}
        title={label}
        onClick={preferences.toggleAmounts}
      >
        <EyeIcon aria-hidden size={17} />
      </button>
      <button type='button' onClick={props.onRules} aria-haspopup='dialog'>
        <BookOpen size={15} aria-hidden />
        {t('Protection rules')}
      </button>
    </div>
  )
}

export function OverviewRules(props: {
  overview?: Overview
  open: boolean
  onOpenChange: (open: boolean) => void
  groupsVisible: boolean
}) {
  const { t } = useTranslation()
  // Delay the sheet bundle until first use, then let the dialog manage
  // closing animation and focus restoration.
  const [mounted, setMounted] = useState(props.open)
  if (!mounted) {
    if (props.open) setMounted(true)
    return null
  }
  let schedule = t(
    'Settlement starts the next day, Beijing time. Late charges can be credited in a later batch.'
  )
  if (props.overview?.settlement_paused) {
    schedule = t(
      'Settlement is paused. Eligible requests are kept for a later batch.'
    )
  } else if (props.overview) {
    schedule = t(
      'Settlement starts at {{time}} the next day, Beijing time. Late charges can be credited in a later batch.',
      { time: props.overview.settlement_time }
    )
  }
  const sections = [
    [
      t('Which requests are covered?'),
      t(
        'The final billing group determines eligibility. Eligible GPT models in groups marked for a full refund are covered.'
      ),
    ],
    [
      t('How is the period determined?'),
      t(
        'Dispatch time must be at or after confirmed degradation and before confirmed recovery. A single error, a disappointing answer or a suspected incident does not qualify on its own.'
      ),
    ],
    [
      t('How much is refunded?'),
      t(
        'We return the actual charge minus other refunds. Restoring an API key limit does not add another credit.'
      ),
    ],
    [t('When will I receive it?'), schedule],
    [
      t('Where do the credits go?'),
      t(
        'Credits go back to the original wallet, membership or subscription when possible. Eligible credits may go to the wallet if the original entitlement has expired or changed.'
      ),
    ],
  ]
  return (
    <Suspense fallback={<span role='status'>{t('Loading…')}</span>}>
      <ReceiptSheet
        open={props.open}
        onOpenChange={props.onOpenChange}
        title={t('GPT protection rules')}
      >
        <div className='qo-rules'>
          <div>
            <h3>
              <ShieldCheck size={21} aria-hidden />
              {t('Full refund for confirmed degradation')}
            </h3>
            <p>
              {t(
                'No application is needed. Credits are returned to your account, not to your bank card or payment method.'
              )}
            </p>
          </div>
          {sections.map(([title, text]) => (
            <section key={title}>
              <h3>{title}</h3>
              <p>{text}</p>
            </section>
          ))}
          {props.groupsVisible && (
            <Link
              to='/group-status'
              search={{ quality: 'covered' }}
              className='qo-primary'
            >
              {t('View group status')}
              <ArrowRight size={16} aria-hidden />
            </Link>
          )}
        </div>
      </ReceiptSheet>
    </Suspense>
  )
}

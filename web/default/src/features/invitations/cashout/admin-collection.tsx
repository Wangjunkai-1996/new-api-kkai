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

import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { cashoutCollectionSchema, readCashout, type CashoutDetail } from './api'
import {
  accountLabel,
  formatCashoutAmount,
  cashoutChannelLabels,
} from './status'
import { usePrivateImage } from './use-private-image'

export function AdminCollection(props: {
  detail: CashoutDetail
  path: string
  disabled: boolean
  onHide: () => void
  onPaid: () => void
  onReconcile: () => void
}) {
  const { t, i18n } = useTranslation()
  const { path, onHide } = props
  const [collection, setCollection] =
    useState<ReturnType<typeof cashoutCollectionSchema.parse>>()
  const [failed, setFailed] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [verified, setVerified] = useState(false)
  const image = usePrivateImage(
    collection ? `${path}/collection/image` : undefined
  )
  useEffect(() => {
    const controller = new AbortController()
    readCashout(
      `${path}/collection`,
      cashoutCollectionSchema,
      controller.signal
    )
      .then((data) => {
        if (!controller.signal.aborted) setCollection(data)
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true)
      })
    return () => controller.abort()
  }, [path])
  const expiresAt = collection?.expiresAt ?? props.detail.collectionExpiresAt
  useEffect(() => {
    const timeout = expiresAt
      ? Math.min(60_000, Date.parse(expiresAt) - Date.now())
      : 60_000
    const handle = window.setTimeout(onHide, Math.max(0, timeout))
    return () => window.clearTimeout(handle)
  }, [expiresAt, onHide])
  const authorized =
    collection && accountLabel(collection.account) && !image.failed && !failed
  return (
    <div className='grid min-w-0 gap-3 rounded-lg border p-3'>
      {(failed || image.failed) && (
        <p role='alert'>
          {t(
            'Collection details unavailable. Check the original payment before continuing.'
          )}
        </p>
      )}
      {authorized && image.url && (
        <>
          <p className='font-medium'>
            {t('Payment account')} · {accountLabel(collection.account)}
          </p>
          <p className='text-center font-medium'>
            {t(cashoutChannelLabels[props.detail.channel])} ·{' '}
            {collection.payeeName}
          </p>
          <p className='text-center text-2xl font-semibold tabular-nums'>
            {formatCashoutAmount(props.detail.cashMinor, i18n.language)}
          </p>
          <img
            src={image.url}
            alt={t('Collection QR code')}
            onLoad={() => setLoaded(true)}
            onError={() => setFailed(true)}
            className='mx-auto max-h-80 max-w-full object-contain'
            draggable={false}
          />
          <p>
            {t(
              'Verify the payee and amount in the payment app before paying. Stop if anything differs.'
            )}
          </p>
          <label className='flex items-start gap-2'>
            <input
              type='checkbox'
              disabled={!loaded || props.disabled}
              checked={verified}
              onChange={(event) => setVerified(event.target.checked)}
              className='mt-1'
            />
            {t('The channel confirms that this exact payment succeeded.')}
          </label>
          <Button
            type='button'
            disabled={props.disabled || !loaded || !verified}
            onClick={props.onPaid}
          >
            {t('Paid, upload screenshot')}
          </Button>
        </>
      )}
      {!image.failed && !failed && !image.url && (
        <p role='status'>{t('Loading...')}</p>
      )}
      <Button
        type='button'
        variant='outline'
        disabled={props.disabled}
        onClick={props.onReconcile}
      >
        {t('Move to reconciliation')}
      </Button>
    </div>
  )
}

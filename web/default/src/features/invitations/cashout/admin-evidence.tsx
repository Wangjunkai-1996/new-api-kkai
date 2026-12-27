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

import { useState, useEffect } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

import { AdminCashoutReceipt } from './admin-receipt'
import { cashoutAttemptSchema, readCashout, type CashoutDetail } from './api'
import { ImageInput, PrivateImage } from './image'
import { RedactionEditor, type MaskRect } from './redaction-editor'
import { formatCashoutTime, formatCashoutAmount } from './status'
import { usePrivateImage } from './use-private-image'

export type CashoutAction = (action: string, data?: object) => Promise<void>
type EvidenceProps = {
  detail: CashoutDetail
  path: string
  disabled: boolean
  allowed: (action: string) => boolean
  run: CashoutAction
  auditToken?: string
}

export function CashoutEvidence(props: EvidenceProps) {
  const { t } = useTranslation()
  const { detail, path, disabled, allowed, run } = props
  const [file, setFile] = useState<File>()
  const [changePhoto, setChangePhoto] = useState(false)
  const [changeReceipt, setChangeReceipt] = useState(false)
  const hasProof = Boolean(detail.proofId && detail.proofVersion)
  const canEdit =
    detail.cashStatus !== 'paid' &&
    detail.isOperator === true &&
    detail.reportedPaid === true
  const showUpload = canEdit && allowed('proofs') && (!hasProof || changePhoto)
  const showReceipt =
    canEdit &&
    !showUpload &&
    hasProof &&
    allowed('receipt') &&
    (!detail.receiptVersion || changeReceipt)
  const showPrivacy = Boolean(
    !showUpload &&
    !showReceipt &&
    hasProof &&
    detail.receiptVersion &&
    (allowed('redactions') || allowed('settle') || allowed('republish'))
  )
  return (
    <div className='grid min-w-0 gap-4'>
      {hasProof && canEdit && (
        <div className='flex flex-wrap gap-2'>
          {allowed('proofs') && (
            <Button
              disabled={disabled}
              type='button'
              variant='outline'
              size='sm'
              onClick={() => {
                setFile(undefined)
                setChangePhoto(!changePhoto)
                setChangeReceipt(false)
              }}
            >
              {changePhoto ? t('Cancel') : t('Replace payment screenshot')}
            </Button>
          )}
          {allowed('receipt') && detail.receiptVersion && !showUpload && (
            <Button
              disabled={disabled}
              type='button'
              variant='outline'
              size='sm'
              onClick={() => setChangeReceipt(!changeReceipt)}
            >
              {changeReceipt ? t('Cancel') : t('Edit payment receipt')}
            </Button>
          )}
        </div>
      )}
      {showUpload && (
        <div className='grid min-w-0 gap-3'>
          <ImageInput
            id='cashout-proof'
            label={t('Payment success screenshot')}
            disabled={disabled}
            onSelect={setFile}
          />
          <Button
            type='button'
            disabled={disabled || !file}
            onClick={() => {
              if (!file) return
              const data = new FormData()
              data.set('file', file)
              void run('proofs', data)
            }}
          >
            {t('Upload payment screenshot')}
          </Button>
        </div>
      )}
      {showReceipt && (
        <AdminCashoutReceipt
          path={path}
          detail={detail}
          disabled={disabled}
          onSubmit={(data) => void run('receipt', data)}
        />
      )}
      {showPrivacy && <PrivacyReview {...props} />}
    </div>
  )
}

function PrivacyReview(props: EvidenceProps) {
  const { t, i18n } = useTranslation()
  const { detail, path, allowed, disabled, run } = props
  const [rects, setRects] = useState<MaskRect[]>([])
  const [dirty, setDirty] = useState(false)
  const [previewToken, setPreviewToken] = useState('')
  const [confirmed, setConfirmed] = useState(false)
  const [retry, setRetry] = useState(0)
  const [reason, setReason] = useState('')
  useEffect(() => {
    if (!previewToken) return
    // The server grant lasts five minutes. Leave time for verification.
    const timer = window.setTimeout(() => {
      setConfirmed(false)
      setPreviewToken('')
    }, 4 * 60_000)
    return () => window.clearTimeout(timer)
  }, [previewToken])
  const published = detail.cashStatus === 'paid'
  const [receipt, setReceipt] =
    useState<ReturnType<typeof cashoutAttemptSchema.parse>['receipt']>()
  const { attemptId, isOperator, version, cashMinor } = detail
  useEffect(() => {
    if (published || !attemptId || !isOperator) return
    const controller = new AbortController()
    readCashout(`${path}/attempt`, cashoutAttemptSchema, controller.signal)
      .then((attempt) => {
        if (controller.signal.aborted) return
        if (
          attempt.attemptId !== attemptId ||
          attempt.expectedVersion !== version ||
          attempt.receipt?.paidMinor !== cashMinor
        ) {
          setReceipt(null)
          return
        }
        setReceipt(attempt.receipt)
      })
      .catch(() => {
        if (!controller.signal.aborted) setReceipt(null)
      })
    return () => controller.abort()
  }, [path, published, isOperator, attemptId, version, cashMinor, retry])
  const action = published ? 'republish' : 'settle'
  const editable =
    allowed('redactions') && (!published || Boolean(props.auditToken))
  const original = usePrivateImage(
    editable ? `${path}/proofs/current` : undefined,
    undefined,
    props.auditToken
  )
  const hasPreview = Boolean(
    detail.copyVersion && !dirty && (!published || allowed('republish'))
  )
  const versions = {
    proofVersion: detail.proofVersion,
    receiptVersion: detail.receiptVersion,
  }
  return (
    <section className='grid min-w-0 gap-3 border-t pt-3'>
      <h3 className='font-semibold'>{t('Review payment and privacy')}</h3>
      {!published && receipt && (
        <dl className='grid min-w-0 grid-cols-[minmax(0,1fr)_minmax(0,1.3fr)] gap-2 break-words'>
          <dt>{t('Transaction ID')}</dt>
          <dd className='font-mono break-all'>{receipt.transactionId}</dd>
          <dt>{t('Internal receipt number')}</dt>
          <dd className='font-mono break-all'>{receipt.receiptNo}</dd>
          <dt>{t('Amount paid (CNY)')}</dt>
          <dd>{formatCashoutAmount(receipt.paidMinor, i18n.language)}</dd>
          <dt>{t('Actual payment time')}</dt>
          <dd>{formatCashoutTime(receipt.paidAt)}</dd>
        </dl>
      )}
      {!published && !receipt && (
        <p role='status'>
          {receipt === null
            ? t('The payment receipt is temporarily unavailable.')
            : t('Loading...')}
        </p>
      )}
      {editable && (
        <>
          {original.url ? (
            <RedactionEditor
              url={original.url}
              disabled={disabled}
              rects={rects}
              onChange={(next) => {
                setDirty(true)
                setConfirmed(false)
                setPreviewToken('')
                setRects(next)
              }}
            />
          ) : (
            <p role='status'>
              {original.failed
                ? t('The image is temporarily unavailable.')
                : t('Loading...')}
            </p>
          )}
          <Button
            type='button'
            variant='outline'
            disabled={disabled || !rects.length || !dirty || !original.url}
            onClick={() => {
              void run('redactions', {
                ...versions,
                ...(published ? { auditToken: props.auditToken } : {}),
                rects: rects.map(({ x, y, width, height }) => ({
                  x,
                  y,
                  width,
                  height,
                })),
              })
            }}
          >
            {t('Generate redacted preview')}
          </Button>
        </>
      )}
      {hasPreview && (
        <>
          <p className='font-medium'>
            {t('Screenshot visible to the applicant')}
          </p>
          <PrivateImage
            key={`${String(detail.copyVersion)}-${retry}`}
            path={`${path}/redactions/current`}
            label={t('Redacted payment screenshot')}
            onReady={(token) => setPreviewToken(token || '')}
            onError={() => {
              setPreviewToken('')
              setConfirmed(false)
            }}
          />
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='justify-self-start'
            disabled={disabled}
            onClick={() => {
              setPreviewToken('')
              setConfirmed(false)
              setReceipt(undefined)
              setRetry(retry + 1)
            }}
          >
            {t('Refresh preview')}
          </Button>
          {allowed(action) && (
            <>
              {published && (
                <label className='grid gap-2'>
                  {t('Reason')}
                  <Input
                    required
                    maxLength={500}
                    value={reason}
                    onChange={(event) => setReason(event.target.value)}
                    disabled={disabled}
                  />
                </label>
              )}
              <label className='flex items-start gap-2'>
                <input
                  type='checkbox'
                  className='mt-1'
                  disabled={
                    disabled || !previewToken || (!published && !receipt)
                  }
                  checked={confirmed}
                  onChange={(event) => setConfirmed(event.target.checked)}
                />
                {t(
                  'I checked the receipt and verified that the applicant preview hides all private details.'
                )}
              </label>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'This records a completed payment. It will not transfer money again.'
                )}
              </p>
              <Button
                disabled={
                  disabled ||
                  !confirmed ||
                  !previewToken ||
                  (!published && !receipt) ||
                  (published && !reason.trim())
                }
                onClick={() => {
                  if (!confirmed || !previewToken || (!published && !receipt)) {
                    return
                  }
                  void run(action, {
                    ...versions,
                    copyVersion: detail.copyVersion,
                    privacyReviewed: true,
                    previewToken,
                    ...(published ? { reason: reason.trim() } : {}),
                  })
                }}
              >
                {published
                  ? t('Republish redacted screenshot')
                  : t('Confirm payment and settle')}
              </Button>
            </>
          )}
        </>
      )}
    </section>
  )
}

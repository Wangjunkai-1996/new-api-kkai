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

import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { requestStatusLabel } from '@/features/requests/status'

import {
  cashoutDetailSchema,
  cashoutFeedbackSchema,
  cashoutPath,
  cashoutReceiptSchema,
  cashoutUserPath,
  cashoutErrorStatus,
  readCashout,
} from './api'
import { PrivateImage } from './image'
import {
  cashoutChannelLabels,
  cashoutStatusLabels,
  formatCashoutAmount,
  formatCashoutTime,
} from './status'
import {
  invitationKey,
  useCashoutActor,
  useCashoutCommand,
  useHidePrivateView,
} from './use-command'

export function CashoutUserDetail(props: {
  id: string
  paid?: boolean
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const actor = useCashoutActor()
  const path = cashoutPath(cashoutUserPath, props.id)
  const [reload, setReload] = useState(0)
  const [confirmWithdraw, setConfirmWithdraw] = useState(false)
  const [confirmFeedback, setConfirmFeedback] = useState(false)
  const [receipt, setReceipt] =
    useState<Awaited<ReturnType<typeof cashoutReceiptSchema.parse>>>()
  const [receiptError, setReceiptError] = useState(false)
  const [copied, setCopied] = useState(false)
  const close = props.onClose
  useHidePrivateView(close)

  const detail = useQuery({
    queryKey: [...invitationKey, 'cashout-user-detail', actor, props.id],
    queryFn: ({ signal }) =>
      readCashout(
        path,
        cashoutDetailSchema.refine((data) => data.cashoutId === props.id),
        signal
      ),
    refetchInterval: 30_000,
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
  })

  const paid =
    (detail.isSuccess && detail.data.cashStatus === 'paid') ||
    (props.paid && detail.isPending)
  const feedback = useQuery({
    queryKey: [...invitationKey, 'cashout-feedback', actor, props.id],
    queryFn: async ({ signal }) =>
      readCashout(
        `${path}/feedback`,
        cashoutFeedbackSchema.nullable(),
        signal
      ).catch((reason: unknown) => {
        if (cashoutErrorStatus(reason) === 404) return null
        throw reason
      }),
    enabled: paid,
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
  })
  const onRefresh = () => {
    void detail.refetch()
    if (paid) void feedback.refetch()
  }
  const command = useCashoutCommand({
    id: props.id,
    onRefresh,
    onForbidden: close,
  })
  const { refetch } = detail
  const deny = useCallback(() => {
    // The copy may have been withheld. Only an order denial revokes the text.
    void refetch()
  }, [refetch])

  useEffect(() => {
    if (!paid) return
    const controller = new AbortController()
    readCashout(
      `${path}/receipt`,
      cashoutReceiptSchema.refine((data) => data.cashoutId === props.id),
      controller.signal
    )
      .then((data) => {
        if (!controller.signal.aborted) setReceipt(data)
      })
      .catch(() => {
        if (!controller.signal.aborted) setReceiptError(true)
      })
    return () => controller.abort()
  }, [path, props.id, paid, reload])

  const current = detail.isSuccess ? detail.data : undefined
  const allowed = current?.allowedActions ?? []
  const canWithdraw =
    current?.cashStatus === 'pending_review' &&
    !current.refundPaused &&
    allowed.includes('withdraw')
  const canFeedback =
    current?.cashStatus === 'paid' && allowed.includes('feedback')
  const activeReceipt = paid ? receipt : undefined
  const imageState =
    current?.receiptImageState === 'withheld'
      ? 'withheld'
      : activeReceipt?.receiptImageState
  const summary = activeReceipt ?? current

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !command.busy) close()
      }}
    >
      <DialogContent className='min-w-0 sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle>{t('Cashout details')}</DialogTitle>
        </DialogHeader>
        {command.message}
        {detail.isPending && !activeReceipt && (
          <p role='status'>{t('Loading...')}</p>
        )}
        {detail.isError && (
          <p role='alert'>
            {t('Cashout information is temporarily unavailable.')}
          </p>
        )}
        {summary && (
          <div className='grid min-w-0 gap-4'>
            <dl className='grid grid-cols-[minmax(0,1fr)_minmax(0,1.25fr)] gap-2 break-words'>
              <dt>{t('Application ID')}</dt>
              <dd className='font-mono'>{props.id}</dd>
              <dt>{t('Status')}</dt>
              <dd>{t(cashoutStatusLabels[current?.cashStatus ?? 'paid'])}</dd>
              <dt>{t('Collection channel')}</dt>
              <dd>{t(cashoutChannelLabels[summary.channel])}</dd>
              <dt>{t('Payee name')}</dt>
              <dd>
                {activeReceipt?.payeeNameMasked ||
                  current?.payeeNameMasked ||
                  '-'}
              </dd>
              <dt>{t('Amount to receive')}</dt>
              <dd className='font-semibold tabular-nums'>
                {formatCashoutAmount(summary.cashMinor, i18n.language)}
              </dd>
              {current?.createdAt && (
                <>
                  <dt>{t('Created At')}</dt>
                  <dd>{formatCashoutTime(current.createdAt)}</dd>
                </>
              )}
              {activeReceipt && (
                <>
                  <dt>{t('Actual payment time')}</dt>
                  <dd>{formatCashoutTime(activeReceipt.paidAt)}</dd>
                  <dt>{t('Settlement time')}</dt>
                  <dd>{formatCashoutTime(activeReceipt.settledAt)}</dd>
                  <dt>{t('Transaction ID')}</dt>
                  <dd className='min-w-0 space-y-1'>
                    <p className='font-mono break-all'>
                      {activeReceipt.transactionId}
                    </p>
                    <Button
                      type='button'
                      variant='outline'
                      size='sm'
                      onClick={() => {
                        void navigator.clipboard
                          .writeText(activeReceipt.transactionId)
                          .then(
                            () => setCopied(true),
                            () => setCopied(false)
                          )
                      }}
                    >
                      {t('Copy transaction ID')}
                    </Button>
                    {copied && <p role='status'>{t('Copied')}</p>}
                  </dd>
                </>
              )}
            </dl>
            {current?.refundPaused && (
              <p role='status'>{t('Cashout paused for a related refund.')}</p>
            )}
            {current?.publicReason && <p>{current.publicReason}</p>}
            {activeReceipt && imageState === 'published' && (
              <PrivateImage
                key={reload}
                path={`${path}/receipt/image`}
                label={t('Redacted payment screenshot')}
                onForbidden={deny}
              />
            )}
            {activeReceipt && imageState !== 'published' && (
              <p role='status'>
                {imageState === 'processing'
                  ? t('The payment screenshot is being prepared.')
                  : t('The image is temporarily unavailable.')}
              </p>
            )}
            {paid && !activeReceipt && !receiptError && (
              <p role='status'>{t('Loading...')}</p>
            )}
            {receiptError && (
              <p role='alert'>
                {t('The payment receipt is temporarily unavailable.')}
              </p>
            )}
            {paid && (
              <Button
                type='button'
                className='justify-self-start'
                variant='outline'
                size='sm'
                onClick={() => {
                  setReceipt(undefined)
                  setReceiptError(false)
                  setCopied(false)
                  setReload(reload + 1)
                  void refetch()
                }}
              >
                {t('Refresh payment receipt')}
              </Button>
            )}
            {canWithdraw && (
              <div className='space-y-2 border-t pt-3'>
                {!confirmWithdraw ? (
                  <Button
                    type='button'
                    variant='outline'
                    disabled={command.blocked}
                    onClick={() => setConfirmWithdraw(true)}
                  >
                    {t('Withdraw application')}
                  </Button>
                ) : (
                  <>
                    <p>
                      {t(
                        'Withdraw this cashout request? Eligible rebates can be claimed again.'
                      )}
                    </p>
                    <div className='flex flex-wrap gap-2'>
                      <Button
                        type='button'
                        variant='outline'
                        disabled={command.busy}
                        onClick={() => setConfirmWithdraw(false)}
                      >
                        {t('Cancel')}
                      </Button>
                      <Button
                        type='button'
                        variant='destructive'
                        disabled={command.blocked}
                        onClick={async () => {
                          if (!current) return
                          const result = await command.send(
                            `${path}/withdraw`,
                            { expectedVersion: current.version },
                            cashoutDetailSchema.partial()
                          )
                          if (result) {
                            setConfirmWithdraw(false)
                            onRefresh()
                          }
                        }}
                      >
                        {t('Confirm withdrawal')}
                      </Button>
                    </div>
                  </>
                )}
              </div>
            )}
            {paid && (
              <div className='space-y-2 border-t pt-3'>
                {feedback.isSuccess && feedback.data && (
                  <p role='status'>
                    <Link
                      to='/requests/$requestId'
                      params={{ requestId: String(feedback.data.ticketId) }}
                      className='text-primary underline'
                    >
                      {t('Feedback ticket {{id}} · {{status}}', {
                        id: feedback.data.ticketId,
                        status: requestStatusLabel(
                          feedback.data.status,
                          t,
                          true
                        ),
                      })}
                    </Link>
                  </p>
                )}
                {!feedback.data &&
                  confirmFeedback &&
                  current &&
                  canFeedback && (
                    <>
                      <p>
                        {t('Send a payment check request for this cashout?')}
                      </p>
                      <div className='flex flex-wrap gap-2'>
                        <Button
                          type='button'
                          variant='outline'
                          onClick={() => setConfirmFeedback(false)}
                        >
                          {t('Cancel')}
                        </Button>
                        <Button
                          type='button'
                          disabled={command.blocked}
                          onClick={async () => {
                            const result = await command.send(
                              `${path}/feedback`,
                              {
                                reasonCode: 'not_received',
                                expectedVersion: current.version,
                              },
                              cashoutFeedbackSchema
                            )
                            if (result) {
                              setConfirmFeedback(false)
                              void feedback.refetch()
                            }
                          }}
                        >
                          {t('Submit feedback')}
                        </Button>
                      </div>
                    </>
                  )}
                {!feedback.data && !confirmFeedback && (
                  <>
                    <Button
                      type='button'
                      variant='outline'
                      disabled={!canFeedback || command.blocked}
                      onClick={() => setConfirmFeedback(true)}
                    >
                      {t('Payment not received')}
                    </Button>
                    {feedback.isError && (
                      <Button
                        type='button'
                        variant='ghost'
                        onClick={() => void feedback.refetch()}
                      >
                        {t('Retry')}
                      </Button>
                    )}
                  </>
                )}
              </div>
            )}
          </div>
        )}
        <Button
          type='button'
          variant='outline'
          className='justify-self-end'
          onClick={close}
        >
          {t('Close')}
        </Button>
      </DialogContent>
    </Dialog>
  )
}

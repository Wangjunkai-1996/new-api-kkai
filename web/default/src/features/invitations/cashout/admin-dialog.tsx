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
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import { AdminCollection } from './admin-collection'
import { CashoutEvidence, type CashoutAction } from './admin-evidence'
import { CashoutReviewActions } from './admin-review'
import {
  cashoutAdminPath,
  cashoutDetailSchema,
  cashoutPath,
  postCashout,
  readCashout,
} from './api'
import { PrivateImage } from './image'
import {
  accountLabel,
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

const auditAccessSchema = z.object({
  token: z.string().min(1),
  expiresAt: z.iso.datetime({ offset: true }),
})

export function CashoutAdminDialog(props: { id: string; onClose: () => void }) {
  const { t, i18n } = useTranslation()
  const actor = useCashoutActor()
  const currentUserId = useAuthStore((state) => state.auth.user?.id)
  const path = cashoutPath(cashoutAdminPath, props.id)
  const [collectionAttempt, setCollectionAttempt] = useState('')
  const [audit, setAudit] = useState<
    z.infer<typeof auditAccessSchema> & { digest?: string }
  >()
  const [refresh, setRefresh] = useState(0)
  const query = useQuery({
    queryKey: [...invitationKey, 'cashout-admin', actor, props.id],
    queryFn: ({ signal }) =>
      readCashout(
        path,
        cashoutDetailSchema.refine((data) => data.cashoutId === props.id),
        signal
      ),
    refetchInterval: collectionAttempt ? 5_000 : 20_000,
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
  })
  const detail = query.isSuccess ? query.data : undefined
  const current = useRef(detail)
  useEffect(() => {
    current.current = detail
  }, [detail])
  const verification = useSecureVerification()
  const command = useCashoutCommand({
    admin: true,
    id: props.id,
    onForbidden: props.onClose,
    onRefresh: () => {
      setRefresh((v) => v + 1)
      setCollectionAttempt('')
      setAudit(undefined)
      void query.refetch()
    },
  })
  const disabled = command.blocked || verification.isActive
  const allowed = (action: string) => {
    if (!detail || !detail.allowedActions?.includes(action)) return false
    if (detail.userId === currentUserId) {
      return false
    }
    if (
      detail.refundPaused &&
      ['claim', 'approve', 'reject'].includes(action)
    ) {
      return false
    }
    return true
  }
  const showingCode = Boolean(
    detail &&
    detail.cashStatus === 'paying' &&
    detail.isOperator &&
    !detail.refundPaused &&
    detail.attemptId &&
    collectionAttempt === detail.attemptId &&
    !detail.reportedPaid &&
    allowed('collection') &&
    allowed('report-paid')
  )
  const hideCollection = useCallback(() => {
    setCollectionAttempt('')
    const data = current.current
    if (!collectionAttempt || !data || data.attemptId !== collectionAttempt) {
      return
    }
    void postCashout(
      `${path}/hide-collection`,
      { expectedVersion: data.version, attemptId: collectionAttempt },
      z.unknown()
    ).catch(() => undefined)
  }, [collectionAttempt, path])

  const close = () => {
    if (collectionAttempt) hideCollection()
    verification.cancel()
    setAudit(undefined)
    props.onClose()
  }
  useHidePrivateView(close)
  useEffect(() => {
    if (!audit) return
    const handle = window.setTimeout(
      () => setAudit(undefined),
      Math.min(60_000, Math.max(0, Date.parse(audit.expiresAt) - Date.now()))
    )
    return () => window.clearTimeout(handle)
  }, [audit])
  if (
    collectionAttempt &&
    detail &&
    (!detail.isOperator ||
      !allowed('collection') ||
      detail.refundPaused ||
      detail.reportedPaid ||
      detail.cashStatus !== 'paying')
  ) {
    setCollectionAttempt('')
  }
  if (
    audit &&
    (!allowed('audit-access') || audit.digest !== detail?.verificationDigest)
  ) {
    setAudit(undefined)
  }
  if (query.isError && (collectionAttempt || audit)) {
    setCollectionAttempt('')
    setAudit(undefined)
  }
  const run: CashoutAction = async (action, body = {}) => {
    if (!detail || disabled || !allowed(action)) return
    const args = {
      expectedVersion: detail.version,
      ...(detail.attemptId ? { attemptId: detail.attemptId } : {}),
    }
    if (['report-paid', 'reconcile', 'hide-collection'].includes(action)) {
      setCollectionAttempt('')
    }
    if (action === 'audit-access') {
      const access = await command.send(
        `${path}/${action}`,
        { ...args, ...body },
        auditAccessSchema,
        { temporary: true }
      )
      if (access) setAudit({ ...access, digest: detail.verificationDigest })
      return
    }
    let proof: string | undefined
    if (
      action === 'claim' ||
      action === 'settle' ||
      action === 'republish' ||
      action === 'close-unpaid'
    ) {
      if (!detail.verificationDigest) {
        toast.error(t('This cashout action is unavailable.'))
        return
      }
      const verified = await verification.requestVerification({
        scope: 'admin.invitation.cashout',
        context: { action, digest: detail.verificationDigest },
        title: t('Verify cashout action'),
      })
      if (
        !verified ||
        current.current?.version !== detail.version ||
        current.current.verificationDigest !== detail.verificationDigest ||
        !current.current.allowedActions?.includes(action) ||
        document.hidden
      ) {
        return
      }
      proof = verified.proof_token
    }
    if (body instanceof FormData) {
      for (const [name, value] of Object.entries(args)) {
        body.set(name, String(value))
      }
    }
    const result = await command.send(
      `${path}/${action}`,
      body instanceof FormData ? body : { ...args, ...body },
      cashoutDetailSchema.partial(),
      { proof }
    )
    if (!result) {
      if (action === 'settle' || action === 'republish') {
        setRefresh((v) => v + 1)
        void query.refetch()
      }
      return
    }
    const refreshed = await query.refetch()
    setRefresh((v) => v + 1)
    if (
      action === 'claim' &&
      refreshed.isSuccess &&
      result.attemptId &&
      refreshed.data.attemptId === result.attemptId
    ) {
      setCollectionAttempt(result.attemptId)
    }
    if (action === 'republish' || action === 'withhold') setAudit(undefined)
    if (action === 'redactions' && detail.cashStatus === 'paid') {
      setAudit(undefined)
    }
    toast.success(t('Cashout updated'))
  }
  return (
    <>
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open && !verification.isActive && !command.busy) close()
        }}
      >
        <DialogContent className='min-w-0 sm:max-w-xl'>
          <DialogHeader>
            <DialogTitle>{t('Cashout details')}</DialogTitle>
          </DialogHeader>
          {command.message}
          {query.isPending && <p role='status'>{t('Loading...')}</p>}
          {query.isError && (
            <div role='alert'>
              <p>{t('Cashout information is temporarily unavailable.')}</p>
              <Button variant='outline' onClick={() => void query.refetch()}>
                {t('Retry')}
              </Button>
            </div>
          )}
          {detail && (
            <div
              key={`${detail.version}-${refresh}`}
              className='grid min-w-0 gap-4'
            >
              <dl className='grid grid-cols-[minmax(0,1fr)_minmax(0,1.3fr)] gap-2 rounded-md border p-3 break-words'>
                <dt>{t('Application ID')}</dt>
                <dd className='font-mono break-all'>{detail.cashoutId}</dd>
                <dt>{t('Status')}</dt>
                <dd>{t(cashoutStatusLabels[detail.cashStatus])}</dd>
                <dt>{t('User')}</dt>
                <dd>{detail.userName || detail.userId}</dd>
                <dt>{t('Collection channel')}</dt>
                <dd>{t(cashoutChannelLabels[detail.channel])}</dd>
                <dt>{t('Payee name')}</dt>
                <dd>{detail.payeeNameMasked}</dd>
                <dt>{t('Amount to receive')}</dt>
                <dd className='font-semibold tabular-nums'>
                  {formatCashoutAmount(detail.cashMinor, i18n.language)}
                </dd>
                {detail.recordCount && (
                  <>
                    <dt>{t('Eligible records')}</dt>
                    <dd>{detail.recordCount}</dd>
                  </>
                )}
                {accountLabel(detail.account) && (
                  <>
                    <dt>{t('Payment account')}</dt>
                    <dd>{accountLabel(detail.account)}</dd>
                  </>
                )}
                {detail.paidAt && (
                  <>
                    <dt>{t('Actual payment time')}</dt>
                    <dd>{formatCashoutTime(detail.paidAt)}</dd>
                  </>
                )}
                {detail.settledAt && (
                  <>
                    <dt>{t('Settlement time')}</dt>
                    <dd>{formatCashoutTime(detail.settledAt)}</dd>
                  </>
                )}
              </dl>
              {detail.closePending && (
                <p role='status'>
                  {t('Unpaid closure awaits independent review.')}
                </p>
              )}
              {detail.refundPaused && (
                <p role='alert'>{t('Cashout paused for a related refund.')}</p>
              )}
              {detail.publicReason && <p>{detail.publicReason}</p>}
              {detail.riskNotes?.map((message) => (
                <p key={message} role='alert'>
                  {message}
                </p>
              ))}
              {showingCode && (
                <AdminCollection
                  detail={detail}
                  path={path}
                  disabled={disabled}
                  onHide={hideCollection}
                  onPaid={() => void run('report-paid')}
                  onReconcile={() => {
                    // A payer without reconciliation privileges may still
                    // stop their own attempt. Hiding the QR moves it to review.
                    if (allowed('reconcile')) {
                      void run('reconcile', { reason: 'payment_uncertain' })
                    } else {
                      void run('hide-collection')
                    }
                  }}
                />
              )}
              {!showingCode && (
                <CashoutEvidence
                  detail={detail}
                  path={path}
                  disabled={disabled}
                  allowed={allowed}
                  run={run}
                  auditToken={audit?.token}
                />
              )}
              {audit && !allowed('redactions') && (
                <PrivateImage
                  path={`${path}/proofs/current`}
                  auditToken={audit.token}
                  label={t('Original payment screenshot')}
                />
              )}
              <CashoutReviewActions
                detail={detail}
                disabled={disabled}
                allowed={allowed}
                run={run}
                showCollection={showingCode}
                audited={Boolean(audit)}
              />
            </div>
          )}
          <Button
            className='justify-self-end'
            disabled={command.busy}
            variant='outline'
            onClick={close}
          >
            {t('Close')}
          </Button>
        </DialogContent>
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}

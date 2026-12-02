import { nanoid } from 'nanoid'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { refundAction, type RefundCase, type RefundItem } from '../refund-api'

const titles: Record<string, string> = {
  'mark-paid': 'Refunded',
  claim: 'Claim payment',
  receipt: 'Verify receipt',
  cancel: 'Cancel unpaid item',
  'cancel-prepare': 'Cancel preparation',
  evidence: 'Submit evidence',
  historical_payment: 'Match original payment',
}
export function RefundCommandForm({
  userId,
  record,
  item,
  canSettle = true,
  topUpID,
  historicalPayment,
  tradeNo,
  onDone,
}: {
  userId: number
  record?: RefundCase
  item?: RefundItem
  canSettle?: boolean
  historicalPayment?: boolean
  tradeNo?: string
  topUpID?: string
  onDone: () => Promise<void>
}) {
  const { t } = useTranslation()
  const redemption = item?.source_kind === 'redemption'
  const receiptTitle = redemption
    ? t('Record offline transfer')
    : t('Verify receipt')
  const actorId = useAuthStore((s) => s.auth.user?.id)
  const [action, setAction] = useState('')
  const [observedState, setObservedState] = useState('unknown')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const inFlight = useRef(false)
  const last = useRef({ digest: '', key: '' })
  let available = ['cancel-prepare']
  if (topUpID) {
    available = [historicalPayment ? 'historical_payment' : 'evidence']
  } else if (item) {
    const canMarkPaid = item.allowed_actions.includes('mark-paid')
    available = item.allowed_actions.filter(
      (action) =>
        (action === 'mark-paid' ||
          (canSettle &&
            (action === 'cancel' ||
              (!canMarkPaid && ['claim', 'receipt'].includes(action))))) &&
        (action === 'claim' ||
          !Number(item.claimed_by) ||
          item.claimed_by === String(actorId)) &&
        !(action === 'cancel' && item.state === 'unknown')
    )
  }
  const cancellingClaim =
    action === 'cancel' &&
    (item?.state === 'claimed' || !!Number(item?.claimed_by))
  const submit = async (
    action: string,
    fields: Record<string, FormDataEntryValue>
  ) => {
    if (inFlight.current || !available.includes(action)) return
    const payload: Record<string, unknown> = { ...fields }
    let path = 'evidence'
    if (topUpID) {
      payload.top_up_id = Number(topUpID)
      if (historicalPayment) {
        payload.kind = 'historical_payment'
        payload.historical_payment = {
          top_up_id: Number(topUpID),
          trade_no: fields.trade_no,
          transaction_id: fields.transaction_id,
          evidence_ref: fields.evidence_ref,
        }
        delete payload.trade_no
        delete payload.transaction_id
        delete payload.evidence_ref
      }
    } else {
      if (!record) return
      path = `${encodeURIComponent(record.refund_id)}/cancel-prepare`
      payload.expected_version = record.version
      if (item) {
        if (redemption && (action === 'receipt' || cancellingClaim)) {
          payload.transaction_id =
            item.transaction_id || `redemption:${item.redemption_id}`
        }
        if (!item.item_id || item.version === undefined) return
        path = `${encodeURIComponent(record.refund_id)}/items/${encodeURIComponent(item.item_id)}/${action}`
        payload.expected_version = item.version
      }
    }
    if (fields.observed_at) {
      payload.observed_at = Math.floor(
        new Date(String(fields.observed_at)).getTime() / 1000
      )
    } else {
      delete payload.observed_at
    }
    const digest = JSON.stringify([path, payload])
    if (last.current.digest !== digest) last.current = { digest, key: nanoid() }
    inFlight.current = true
    setBusy(true)
    setError('')
    try {
      await refundAction(userId, path, payload, last.current.key)
      setAction('')
      last.current = { digest: '', key: '' }
    } catch (err) {
      setError(
        getServerErrorMessage(
          err,
          redemption
            ? t('Check the offline transfer before retrying.')
            : t('Check the original payment before retrying.')
        )
      )
    } finally {
      try {
        await onDone()
      } finally {
        inFlight.current = false
        setBusy(false)
      }
    }
  }
  const field = (
    name: string,
    label: string,
    type = 'text',
    required = true
  ) => (
    <label className='block'>
      {t(label)}
      <Input
        name={name}
        type={type}
        required={required}
        step={type === 'datetime-local' ? 1 : undefined}
      />
    </label>
  )
  return (
    <div className='space-y-2'>
      {available.includes('mark-paid') && (
        <p className='text-muted-foreground text-sm'>
          {t(
            'After you send the refund, select “Refunded” on the corresponding order to record the payment.'
          )}
        </p>
      )}
      <div className='flex flex-wrap gap-2'>
        {available.map((a) => (
          <Button
            key={a}
            disabled={busy}
            variant={a === 'mark-paid' ? 'default' : 'outline'}
            onClick={() => {
              if (a === 'mark-paid') {
                void submit(a, {})
                return
              }
              setObservedState('unknown')
              setAction(a)
              setError('')
            }}
          >
            {a === 'receipt' ? receiptTitle : t(titles[a])}
          </Button>
        ))}
      </div>
      {error && <p role='alert'>{error}</p>}
      {action && available.includes(action) && (
        <form
          key={action}
          onSubmit={(event) => {
            event.preventDefault()
            void submit(
              action,
              Object.fromEntries(new FormData(event.currentTarget))
            )
          }}
          className='grid gap-2 rounded-md border p-3 sm:grid-cols-2'
        >
          <strong className='sm:col-span-2'>
            {action === 'receipt' ? receiptTitle : t(titles[action])}
          </strong>
          {action === 'historical_payment' && (
            <>
              <label>
                {t('Order number')}
                <Input
                  name='trade_no'
                  defaultValue={tradeNo || ''}
                  required
                  readOnly={!!tradeNo}
                />
              </label>
              {field('transaction_id', 'Original payment ID')}
            </>
          )}
          {action === 'evidence' && (
            <label>
              {t('Evidence type')}
              <select name='kind' className='w-full rounded-md border p-2'>
                {[
                  'external_refund',
                  'chargeback',
                  'in_flight',
                  'failed',
                  'paid_check',
                ].map((v, i) => (
                  <option key={v} value={v}>
                    {t(
                      [
                        'External refund',
                        'Chargeback',
                        'Pending refund',
                        'Failed refund',
                        'Verify payment',
                      ][i]
                    )}
                  </option>
                ))}
              </select>
            </label>
          )}
          {action !== 'receipt' &&
            field(
              'reason',
              'Reason',
              'text',
              action !== 'claim' || !!Number(item?.claimed_by)
            )}
          {action !== 'cancel-prepare' &&
            (action !== 'claim' || !!Number(item?.claimed_by)) &&
            field('evidence_ref', 'Evidence reference')}
          {cancellingClaim && (
            <>
              {!redemption && field('transaction_id', 'Original payment ID')}
              {field('observed_at', 'Verification time', 'datetime-local')}
              <label className='sm:col-span-2'>
                <input
                  type='checkbox'
                  name='observed_state'
                  value='failed'
                  required
                  className='me-2'
                />
                {redemption
                  ? t('I verified that the offline transfer was not paid.')
                  : t(
                      'I verified with the payment channel that this refund was not paid.'
                    )}
              </label>
            </>
          )}
          {(action === 'receipt' || action === 'evidence') && (
            <>
              {!redemption &&
                field(
                  'transaction_id',
                  'Original payment ID',
                  'text',
                  action === 'evidence' || observedState !== 'unknown'
                )}
              {field(
                'provider_refund_id',
                redemption ? 'Offline transfer reference' : 'Channel refund ID',
                'text',
                action === 'evidence' || observedState === 'succeeded'
              )}
              {field(
                'currency',
                'Currency',
                'text',
                action === 'evidence' || observedState === 'succeeded'
              )}
              {field(
                'amount_minor',
                'Amount in minor units',
                'text',
                action === 'evidence' || observedState === 'succeeded'
              )}
              {field(
                'observed_at',
                'Verification time',
                'datetime-local',
                action === 'evidence' || observedState !== 'unknown'
              )}
            </>
          )}
          {action === 'receipt' && (
            <label>
              {redemption ? t('Offline transfer status') : t('Channel result')}
              <select
                name='observed_state'
                value={observedState}
                onChange={(e) => setObservedState(e.target.value)}
                className='w-full rounded-md border p-2'
              >
                <option value='unknown'>{t('Under review')}</option>
                <option value='succeeded'>{t('Refunded')}</option>
                <option value='failed'>{t('Failed')}</option>
              </select>
            </label>
          )}
          <div className='flex gap-2 sm:col-span-2'>
            <Button type='submit' disabled={busy}>
              {t('Confirm')}
            </Button>
            <Button
              type='button'
              variant='outline'
              disabled={busy}
              onClick={() => setAction('')}
            >
              {t('Back')}
            </Button>
          </div>
        </form>
      )}
    </div>
  )
}

import { nanoid } from 'nanoid'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { refundAction, type RefundCase, type RefundItem } from '../refund-api'

const titles: Record<string, string> = {
  claim: 'Claim payment',
  receipt: 'Verify receipt',
  cancel: 'Cancel unpaid item',
  'cancel-prepare': 'Cancel preparation',
  evidence: 'Submit evidence',
}
export function RefundCommandForm({
  userId,
  record,
  item,
  topUpID,
  opening,
  onDone,
}: {
  userId: number
  record?: RefundCase
  item?: RefundItem
  opening?: boolean
  topUpID?: string
  onDone: () => Promise<void>
}) {
  const { t } = useTranslation()
  const actorId = useAuthStore((s) => s.auth.user?.id)
  const [action, setAction] = useState('')
  const [observedState, setObservedState] = useState('unknown')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const inFlight = useRef(false)
  const last = useRef({ digest: '', key: '' })
  let available = ['cancel-prepare']
  if (topUpID || opening) {
    available = ['evidence']
  } else if (item) {
    available = item.allowed_actions.filter(
      (action) =>
        ['claim', 'receipt', 'cancel'].includes(action) &&
        (action === 'claim' ||
          !Number(item.claimed_by) ||
          item.claimed_by === String(actorId)) &&
        !(action === 'cancel' && item.state === 'unknown')
    )
  }
  const cancellingClaim =
    action === 'cancel' &&
    (item?.state === 'claimed' || !!Number(item?.claimed_by))
  const submit = async (e: React.FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    if (inFlight.current || !available.includes(action)) return
    const fields = Object.fromEntries(new FormData(e.currentTarget))
    const payload: Record<string, unknown> = { ...fields }
    let signedBody: string | undefined
    let path = 'evidence'
    if (opening) {
      try {
        const openingPayload: unknown = JSON.parse(String(fields.opening))
        if (
          !openingPayload ||
          typeof openingPayload !== 'object' ||
          Array.isArray(openingPayload)
        ) {
          throw new Error()
        }
        // Signed amounts can exceed JavaScript's safe integer range.
        signedBody = `{"kind":"opening","reason":${JSON.stringify(String(fields.reason))},"opening":${String(fields.opening)}}`
      } catch {
        setError(t('Invalid JSON'))
        return
      }
    } else if (topUpID) {
      payload.top_up_id = Number(topUpID)
    } else {
      if (!record) return
      path = `${encodeURIComponent(record.refund_id)}/cancel-prepare`
      payload.expected_version = record.version
      if (item) {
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
    const body = signedBody ?? payload
    const digest = JSON.stringify([path, body])
    if (last.current.digest !== digest) last.current = { digest, key: nanoid() }
    inFlight.current = true
    setBusy(true)
    setError('')
    try {
      await refundAction(userId, path, body, last.current.key)
      setAction('')
      last.current = { digest: '', key: '' }
    } catch (err) {
      setError(
        getServerErrorMessage(
          err,
          t('Check the original payment before retrying.')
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
      <div className='flex flex-wrap gap-2'>
        {available.map((a) => (
          <Button
            key={a}
            disabled={busy}
            variant='outline'
            onClick={() => {
              setObservedState('unknown')
              setAction(a)
              setError('')
            }}
          >
            {t(titles[a])}
          </Button>
        ))}
      </div>
      {error && <p role='alert'>{error}</p>}
      {action && available.includes(action) && (
        <form
          key={action}
          onSubmit={submit}
          className='grid gap-2 rounded-md border p-3 sm:grid-cols-2'
        >
          <strong className='sm:col-span-2'>{t(titles[action])}</strong>
          {opening && (
            <label className='sm:col-span-2'>
              {t('Signed opening balance evidence (JSON)')}
              <textarea
                name='opening'
                className='block w-full rounded-md border p-2'
                required
              />
            </label>
          )}
          {action === 'evidence' && !opening && (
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
          {!opening &&
            action !== 'cancel-prepare' &&
            (action !== 'claim' || !!Number(item?.claimed_by)) &&
            field('evidence_ref', 'Evidence reference')}
          {cancellingClaim && (
            <>
              {field('transaction_id', 'Original payment ID')}
              {field('observed_at', 'Verification time', 'datetime-local')}
              <label className='sm:col-span-2'>
                <input
                  type='checkbox'
                  name='observed_state'
                  value='failed'
                  required
                  className='me-2'
                />
                {t(
                  'I verified with the payment channel that this refund was not paid.'
                )}
              </label>
            </>
          )}
          {!opening && (action === 'receipt' || action === 'evidence') && (
            <>
              {field(
                'transaction_id',
                'Original payment ID',
                'text',
                action === 'evidence' || observedState !== 'unknown'
              )}
              {field(
                'provider_refund_id',
                'Channel refund ID',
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
              {t('Channel result')}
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

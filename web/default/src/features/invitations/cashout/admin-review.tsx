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

import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

import type { CashoutAction } from './admin-evidence'
import type { CashoutDetail } from './api'

export function CashoutReviewActions(props: {
  detail: CashoutDetail
  allowed: (action: string) => boolean
  run: CashoutAction
  disabled: boolean
  showCollection: boolean
  audited: boolean
}) {
  const { t } = useTranslation()
  const id = useId()
  const [selected, setSelected] = useState('')
  const [reason, setReason] = useState('')
  const [decision, setDecision] = useState<'approve' | 'reject'>('approve')
  const [extra, setExtra] = useState('')
  const { detail, allowed, disabled, run } = props
  const actions = [
    { key: 'approve', label: t('Approve'), status: 'pending_review' },
    {
      key: 'reject',
      label: t('Reject'),
      status: 'pending_review',
      reason: true,
    },
    { key: 'review', label: t('Review unpaid closure'), reason: true },
    {
      key: 'claim',
      label: t('Verify and claim payment'),
      status: 'awaiting_payment',
    },
    { key: 'reconcile', label: t('Move to reconciliation'), reason: true },
    {
      key: 'assign-reconciliation',
      label: t('Assign reconciliation'),
      reason: true,
      extra: t('New operator ID'),
    },
    {
      key: 'close-unpaid',
      label: t('Request closure without payment'),
      reason: true,
      extra: t('Statement evidence reference'),
    },
    {
      key: 'audit-access',
      label: t('View archived payment screenshot'),
      reason: true,
      status: 'paid',
    },
    {
      key: 'withhold',
      label: t('Withhold applicant screenshot'),
      reason: true,
      status: 'paid',
    },
  ].filter(
    (item) =>
      allowed(item.key) &&
      (!item.status || item.status === detail.cashStatus) &&
      !(item.key === 'audit-access' && props.audited)
  )
  const current = actions.find((item) => item.key === selected)
  if (props.showCollection) return null
  return (
    <div className='grid min-w-0 gap-3'>
      {detail.cashStatus !== 'paid' &&
        detail.attemptId &&
        !detail.reportedPaid && (
          <div className='space-y-2 rounded-md border p-3'>
            <p role='status'>
              {t(
                'Check the original channel statement. Do not scan or pay again.'
              )}
            </p>
            {allowed('report-paid') && (
              <Button
                disabled={disabled}
                onClick={() => setSelected('report-paid')}
              >
                {t('Original payment verified')}
              </Button>
            )}
            {selected === 'report-paid' && allowed('report-paid') && (
              <div className='flex flex-wrap gap-2'>
                <Button
                  disabled={disabled}
                  onClick={() => void run('report-paid')}
                >
                  {t('Confirm payment success and add evidence')}
                </Button>
                <Button
                  variant='outline'
                  disabled={disabled}
                  onClick={() => setSelected('')}
                >
                  {t('Cancel')}
                </Button>
              </div>
            )}
          </div>
        )}
      {!current && selected !== 'report-paid' && (
        <div className='flex flex-wrap gap-2'>
          {actions.map((item) => (
            <Button
              type='button'
              key={item.key}
              variant={
                item.key === 'approve' || item.key === 'claim'
                  ? 'default'
                  : 'outline'
              }
              disabled={disabled}
              onClick={() => {
                setReason('')
                setDecision('approve')
                setExtra('')
                setSelected(item.key)
              }}
            >
              {item.label}
            </Button>
          ))}
        </div>
      )}
      {current && (
        <form
          className='grid gap-3 rounded-md border p-3'
          onSubmit={(event) => {
            event.preventDefault()
            if (
              disabled ||
              (current.reason && !reason.trim()) ||
              (Boolean(current.extra) && !extra.trim())
            ) {
              return
            }
            let payload: object = { reason: reason.trim() }
            if (selected === 'claim' || selected === 'approve') payload = {}
            if (selected === 'review') {
              payload = { decision, note: reason.trim() }
            }
            if (selected === 'assign-reconciliation') {
              const operatorId = Number(extra)
              if (!Number.isSafeInteger(operatorId) || operatorId <= 0) return
              payload = { reason: reason.trim(), operatorId }
            }
            if (selected === 'close-unpaid') {
              payload = { reason: reason.trim(), evidenceRef: extra.trim() }
            }
            if (selected === 'withhold') {
              payload = {
                reason: reason.trim(),
                copyVersion: detail.copyVersion,
              }
            }
            void run(current.key, payload)
          }}
        >
          <h3 className='font-semibold'>{current.label}</h3>
          {selected === 'claim' && (
            <p>
              {t(
                'Claim only if this cashout has not been paid. Only the assigned operator may view the collection code.'
              )}
            </p>
          )}
          {selected === 'approve' && (
            <p>
              {t(
                'Check the rebate sources and refund status. Approval does not transfer money.'
              )}
            </p>
          )}
          {selected === 'close-unpaid' && (
            <p>
              {t(
                'Confirm there is no successful or pending payment. A second reviewer must verify the evidence.'
              )}
            </p>
          )}
          {selected === 'review' && (
            <select
              className='bg-background rounded-md border p-2'
              aria-label={t('Review decision')}
              value={decision}
              disabled={disabled}
              onChange={(event) =>
                setDecision(
                  event.target.value === 'approve' ? 'approve' : 'reject'
                )
              }
            >
              <option value='approve'>{t('Approve')}</option>
              <option value='reject'>{t('Reject')}</option>
            </select>
          )}
          {current.reason && (
            <div className='grid gap-2'>
              <Label htmlFor={`${id}-reason`}>
                {selected === 'reject'
                  ? t('Reason visible to applicant')
                  : t('Reason')}
              </Label>
              <Textarea
                id={`${id}-reason`}
                value={reason}
                onChange={(event) => setReason(event.target.value)}
                required
                disabled={disabled}
                maxLength={500}
              />
            </div>
          )}
          {current.extra && (
            <div className='grid gap-2'>
              <Label htmlFor={`${id}-extra`}>{current.extra}</Label>
              <Input
                id={`${id}-extra`}
                value={extra}
                onChange={(event) => setExtra(event.target.value)}
                required
                disabled={disabled}
                maxLength={128}
                pattern={
                  selected === 'assign-reconciliation'
                    ? '[1-9][0-9]*'
                    : undefined
                }
              />
            </div>
          )}
          <div className='flex flex-wrap gap-2'>
            <Button
              type='submit'
              disabled={
                disabled ||
                (current.reason && !reason.trim()) ||
                (Boolean(current.extra) && !extra.trim())
              }
            >
              {t('Confirm')}
            </Button>
            <Button
              type='button'
              variant='outline'
              disabled={disabled}
              onClick={() => setSelected('')}
            >
              {t('Cancel')}
            </Button>
          </div>
        </form>
      )}
    </div>
  )
}

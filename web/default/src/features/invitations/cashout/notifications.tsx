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

import { useMutation, useQuery } from '@tanstack/react-query'
import { Bell } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'

import {
  cashoutAdminPath,
  cashoutUserPath,
  postCashout,
  readCashout,
} from './api'
import { formatCashoutTime } from './status'
import { invitationKey, useCashoutActor } from './use-command'

const notificationsSchema = z.object({
  unread: z.number().int().nonnegative(),
  items: z.array(
    z.object({
      eventId: z.string().min(1),
      cashoutId: z.string().min(1),
      action: z.string().min(1),
      createdAt: z.iso.datetime({ offset: true }),
    })
  ),
})

export function CashoutNotifications(props: {
  admin?: boolean
  onOpen: (cashoutId: string) => void
}) {
  const { t } = useTranslation()
  const actor = useCashoutActor()
  const path = props.admin ? cashoutAdminPath : cashoutUserPath
  const notifications = useQuery({
    queryKey: [...invitationKey, 'cashout-notifications', actor, path],
    queryFn: ({ signal }) =>
      readCashout(`${path}/notifications`, notificationsSchema, signal),
    refetchInterval: 30_000,
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
  })
  const mark = useMutation({
    mutationFn: (eventId: string) =>
      postCashout(`${path}/notifications-read`, { eventId }, z.unknown()),
    onSuccess: async () => {
      await notifications.refetch()
    },
    retry: false,
    meta: { errorToast: false },
  })
  const labels = new Map([
    ['approve', t('Request approved')],
    ['reject', t('Request rejected')],
    ['settle', t('Paid')],
    ['refund-closed', t('Cashout closed after a refund')],
    ['close-unpaid', t('Closed Without Payment')],
    ['withhold', t('Payment screenshot withheld')],
    ['republish', t('Payment screenshot updated')],
    ['create', t('New cashout application')],
    ['reconcile', t('Awaiting Reconciliation')],
    ['collection-expired', t('Collection code access expired')],
    ['assign-reconciliation', t('Reconciliation assigned')],
    ['feedback', t('Payment not received')],
    ['receipt-issue', t('Payment receipt needs review')],
    ['close-review', t('Unpaid closure awaits independent review.')],
  ])
  if (notifications.isError) {
    return (
      <p role='alert' className='mb-3 text-sm'>
        {t('Notifications')} ·{' '}
        {t('Cashout information is temporarily unavailable.')}{' '}
        <Button
          type='button'
          variant='link'
          size='sm'
          onClick={() => void notifications.refetch()}
        >
          {t('Retry')}
        </Button>
      </p>
    )
  }
  if (!notifications.isSuccess || !notifications.data.unread) return null
  return (
    <section
      className='mb-4 grid min-w-0 gap-2 rounded-md border p-3 text-sm'
      aria-label={t('Notifications')}
    >
      <h3 className='flex items-center gap-2 font-medium' aria-live='polite'>
        <Bell className='size-4' aria-hidden='true' />
        {t('Unread updates')} ({notifications.data.unread})
      </h3>
      <ul className='max-h-44 min-w-0 divide-y overflow-auto'>
        {notifications.data.items.map((item) => (
          <li
            key={item.eventId}
            className='flex min-w-0 flex-wrap items-center justify-between gap-2 py-2'
          >
            <div className='min-w-0'>
              <p>
                {labels.get(item.action) ?? t('Cashout updated')} ·{' '}
                <span className='font-mono break-all'>{item.cashoutId}</span>
              </p>
              <time
                className='text-muted-foreground text-xs'
                dateTime={item.createdAt}
              >
                {formatCashoutTime(item.createdAt)}
              </time>
            </div>
            <div className='flex flex-wrap gap-2'>
              <Button
                size='sm'
                type='button'
                variant='outline'
                onClick={() => props.onOpen(item.cashoutId)}
              >
                {t('View details')}
              </Button>
              <Button
                size='sm'
                type='button'
                variant='ghost'
                disabled={mark.isPending}
                onClick={() => mark.mutate(item.eventId)}
              >
                {t('Mark as read')}
              </Button>
            </div>
          </li>
        ))}
      </ul>
      {mark.isError && (
        <p role='alert'>{t('The cashout request could not be completed.')}</p>
      )}
    </section>
  )
}

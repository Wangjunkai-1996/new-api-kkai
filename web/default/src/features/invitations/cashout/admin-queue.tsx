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

import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'

import { PaginationControls } from '../components/pagination-controls'
import { CashoutAdminDialog } from './admin-dialog'
import { CashoutNotifications } from './notifications'
import {
  cashoutChannelLabels,
  cashoutStatusLabels,
  formatCashoutAmount,
  formatCashoutTime,
} from './status'
import { useCashoutQueue, type CashoutQueueFilter } from './use-capabilities'
import { useCashoutActor } from './use-command'

const pageSize = 20

export function CashoutQueue() {
  const { t, i18n } = useTranslation()
  const actor = useCashoutActor()
  const [page, setPage] = useState(1)
  const [status, setStatus] = useState('pending_review')
  const [opened, setOpened] = useState('')
  const [filter, setFilter] = useState<CashoutQueueFilter>({})
  const [from, setFrom] = useState('')
  const query = useCashoutQueue(true, status, page, filter)
  return (
    <>
      <CashoutNotifications admin onOpen={setOpened} />
      <div className='mb-3 flex flex-wrap items-center justify-between gap-2'>
        <select
          className='bg-background rounded-md border p-2 text-sm'
          aria-label={t('Filter by status')}
          value={status}
          onChange={(event) => {
            setStatus(event.target.value)
            setPage(1)
            setOpened('')
          }}
        >
          <option value=''>{t('All Status')}</option>
          <option value='closed'>{t('Closed')}</option>
          {Object.entries(cashoutStatusLabels).map(([key, label]) => (
            <option key={key} value={key}>
              {t(label)}
            </option>
          ))}
        </select>
        <Button
          variant='outline'
          size='sm'
          disabled={query.isFetching}
          onClick={() => void query.refetch()}
        >
          {t('Refresh')}
        </Button>
      </div>
      <form
        className='mb-4 grid min-w-0 gap-2 sm:grid-cols-2 lg:grid-cols-4'
        onSubmit={(event) => {
          event.preventDefault()
          const data = new FormData(event.currentTarget)
          const cashoutId = String(data.get('cashoutId') || '').trim()
          const userId = Number(data.get('userId'))
          const to = String(data.get('to') || '')
          if (userId && !Number.isSafeInteger(userId)) return
          setFilter({
            ...(cashoutId && { cashoutId }),
            ...(userId && { userId }),
            ...(from && { from: new Date(from).toISOString() }),
            ...(to && { to: new Date(to).toISOString() }),
          })
          setPage(1)
        }}
        onReset={() => {
          setFrom('')
          setFilter({})
          setPage(1)
        }}
      >
        <label className='grid min-w-0 gap-1 text-sm'>
          {t('Application ID')}
          <Input
            name='cashoutId'
            autoComplete='off'
            pattern='[A-Za-z0-9_\-]{1,64}'
            maxLength={64}
          />
        </label>
        <label className='grid min-w-0 gap-1 text-sm'>
          {t('User ID')}
          <Input
            name='userId'
            inputMode='numeric'
            pattern='[1-9][0-9]{0,14}'
            autoComplete='off'
          />
        </label>
        <label className='grid min-w-0 gap-1 text-sm'>
          {t('Start Time')}
          <Input
            name='from'
            type='datetime-local'
            step={1}
            value={from}
            onChange={(event) => setFrom(event.target.value)}
          />
        </label>
        <label className='grid min-w-0 gap-1 text-sm'>
          {t('End Time')}
          <Input
            name='to'
            type='datetime-local'
            step={1}
            min={from || undefined}
          />
        </label>
        <div className='flex flex-wrap gap-2 sm:col-span-2'>
          <Button size='sm' type='submit'>
            {t('Search')}
          </Button>
          <Button size='sm' type='reset' variant='outline'>
            {t('Clear')}
          </Button>
        </div>
      </form>
      {query.isPending && <p role='status'>{t('Loading...')}</p>}
      {query.isError && (
        <ErrorState
          title={t('Cashout information is temporarily unavailable.')}
          onRetry={() => void query.refetch()}
        />
      )}
      {query.isSuccess && query.data.items.length === 0 && (
        <EmptyState title={t('No rebate requests')} bordered />
      )}
      {query.isSuccess && query.data.items.length > 0 && (
        <div className='overflow-x-auto rounded-md border'>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t('Application ID')}</TableHead>
                <TableHead>{t('User')}</TableHead>
                <TableHead>{t('Amount')}</TableHead>
                <TableHead>{t('Collection channel')}</TableHead>
                <TableHead>{t('Status')}</TableHead>
                <TableHead>{t('Created At')}</TableHead>
                <TableHead>{t('Actions')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {query.data.items.map((row) => (
                <TableRow key={row.cashoutId}>
                  <TableCell className='font-mono'>{row.cashoutId}</TableCell>
                  <TableCell>{row.userName || row.userId}</TableCell>
                  <TableCell className='tabular-nums'>
                    {formatCashoutAmount(row.cashMinor, i18n.language)}
                  </TableCell>
                  <TableCell>{t(cashoutChannelLabels[row.channel])}</TableCell>
                  <TableCell>
                    {t(cashoutStatusLabels[row.cashStatus])}
                    {row.refundPaused && (
                      <p className='text-muted-foreground text-xs'>
                        {t('Cashout paused for a related refund.')}
                      </p>
                    )}
                  </TableCell>
                  <TableCell>{formatCashoutTime(row.createdAt)}</TableCell>
                  <TableCell>
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() => setOpened(row.cashoutId)}
                    >
                      {t('View details')}
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
      {query.isSuccess && (
        <PaginationControls
          page={page}
          pageSize={pageSize}
          total={query.data.total}
          onPageChange={setPage}
        />
      )}
      {opened && (
        <CashoutAdminDialog
          key={actor + opened}
          id={opened}
          onClose={() => setOpened('')}
        />
      )}
    </>
  )
}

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
import { ClipboardList } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { useAuthStore } from '@/stores/auth-store'

import { getMyRebateRequests } from '../../api'
import { requireInvitationPage } from '../../api/result'
import { cashoutRowSchema } from '../../cashout/api'
import { CashoutNotifications } from '../../cashout/notifications'
import {
  cashoutChannelLabels,
  cashoutStatusLabels,
  formatCashoutAmount,
  formatCashoutTime,
} from '../../cashout/status'
import { useCashoutActor } from '../../cashout/use-command'
import { CashoutUserDetail } from '../../cashout/user-detail'
import {
  formatInvitationDate,
  formatRebateAmount,
  formatSalesAmount,
} from '../../format'
import {
  rebateRequestStatusLabel,
  rebateStatusVariant,
} from '../../status-label'
import type { RebateRequest } from '../../types'
import { PaginationControls } from '../pagination-controls'

const PAGE_SIZE = 10

const isRebateRequest = (value: unknown): value is RebateRequest => {
  if (value === null || typeof value !== 'object') return false
  const request = value as Partial<RebateRequest>
  return (
    typeof request.id === 'number' &&
    Number.isSafeInteger(request.id) &&
    typeof request.userId === 'number' &&
    Number.isSafeInteger(request.userId) &&
    typeof request.amount === 'number' &&
    Number.isFinite(request.amount) &&
    typeof request.status === 'string' &&
    Array.isArray(request.rebateRecordIds) &&
    request.rebateRecordIds.every(
      (id) => typeof id === 'number' && Number.isSafeInteger(id)
    )
  )
}

export const RebateRequests = (props: { includeCash?: boolean }) => {
  const actor = useCashoutActor()
  const { t, i18n } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [page, setPage] = useState(1)
  const [opened, setOpened] = useState<{
    id: string
    actor: string
    paid: boolean
  }>()
  const query = useQuery({
    refetchInterval: 30_000,
    queryKey: [
      'kkai',
      'invitations',
      'rebate-requests',
      userId,
      page,
      actor,
      props.includeCash === true,
    ],
    enabled: !!userId,
    queryFn: async ({ signal }) => {
      const response = await getMyRebateRequests(
        {
          page,
          pageSize: PAGE_SIZE,
          ...(props.includeCash ? { includeCash: true } : {}),
        },
        signal
      )
      if (props.includeCash && response.data?.historyVersion !== 2) {
        throw new Error(t('Failed to load rebate requests'))
      }
      return requireInvitationPage(
        response,
        'Failed to load rebate requests',
        (row): row is RebateRequest =>
          isRebateRequest(row) &&
          ((!props.includeCash && row.settlementMethod !== 'cash') ||
            row.settlementMethod === 'balance' ||
            row.settlementMethod === 'sales_external' ||
            (row.settlementMethod === 'cash' &&
              cashoutRowSchema.safeParse(row).success))
      )
    },
  })

  if (!userId) return null

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Rebate Requests')}</CardTitle>
      </CardHeader>
      <CardContent>
        {props.includeCash && (
          <CashoutNotifications
            key={actor}
            onOpen={(id) => setOpened({ id, actor, paid: false })}
          />
        )}
        {query.isPending && <Skeleton className='h-56 w-full' />}
        {query.isError && (
          <ErrorState
            title={t('Failed to load rebate requests')}
            description={query.error.message}
            onRetry={() => void query.refetch()}
          />
        )}
        {query.isSuccess && query.data.items.length === 0 && (
          <EmptyState
            icon={ClipboardList}
            title={t('No rebate requests')}
            bordered
          />
        )}
        {query.isSuccess && query.data.items.length > 0 && (
          <div className='overflow-x-auto rounded-md border'>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>{t('Amount')}</TableHead>
                  {props.includeCash && (
                    <TableHead>{t('Claim method')}</TableHead>
                  )}
                  <TableHead>{t('Status')}</TableHead>
                  <TableHead>{t('Created At')}</TableHead>
                  <TableHead>{t('Review Note')}</TableHead>
                  <TableHead>{t('Issue Confirmed At')}</TableHead>
                  {props.includeCash && <TableHead>{t('Actions')}</TableHead>}
                </TableRow>
              </TableHeader>
              <TableBody>
                {query.data.items.map((request) => {
                  const cash =
                    request.settlementMethod === 'cash'
                      ? cashoutRowSchema.safeParse(request)
                      : undefined
                  if (cash?.success) {
                    const item = cash.data
                    return (
                      <TableRow key={request.id}>
                        <TableCell className='tabular-nums'>
                          {formatCashoutAmount(item.cashMinor, i18n.language)}
                        </TableCell>
                        <TableCell>
                          {t(cashoutChannelLabels[item.channel])}
                        </TableCell>
                        <TableCell>
                          <Badge
                            variant={
                              item.cashStatus === 'paid'
                                ? 'default'
                                : 'secondary'
                            }
                          >
                            {t(cashoutStatusLabels[item.cashStatus])}
                          </Badge>
                          {item.refundPaused && (
                            <p className='text-muted-foreground text-xs'>
                              {t('Cashout paused for a related refund.')}
                            </p>
                          )}
                        </TableCell>
                        <TableCell>
                          {formatInvitationDate(request.createdAt)}
                        </TableCell>
                        <TableCell className='max-w-64 whitespace-normal'>
                          {item.publicReason || '-'}
                        </TableCell>
                        <TableCell>
                          {formatCashoutTime(item.settledAt)}
                        </TableCell>
                        <TableCell>
                          <Button
                            type='button'
                            variant='outline'
                            size='sm'
                            onClick={() =>
                              setOpened({
                                id: item.cashoutId,
                                actor,
                                paid: item.cashStatus === 'paid',
                              })
                            }
                          >
                            {t('View details')}
                          </Button>
                        </TableCell>
                      </TableRow>
                    )
                  }
                  return (
                    <TableRow key={request.id}>
                      <TableCell className='tabular-nums'>
                        {request.requestKind === 'sales'
                          ? formatSalesAmount(
                              request.amount,
                              request.creditCurrency ?? 'legacy_075'
                            )
                          : formatRebateAmount(request.amount)}
                      </TableCell>
                      {props.includeCash && (
                        <TableCell>
                          {request.requestKind === 'sales'
                            ? t('External rebate')
                            : t('Transfer to Balance')}
                        </TableCell>
                      )}
                      <TableCell>
                        <Badge
                          variant={rebateStatusVariant(
                            request.issuedAt ? 'completed' : request.status
                          )}
                        >
                          {t(rebateRequestStatusLabel(request.status, request))}
                        </Badge>
                      </TableCell>
                      <TableCell>
                        {formatInvitationDate(request.createdAt)}
                      </TableCell>
                      <TableCell className='max-w-64 whitespace-normal'>
                        {request.issueNote ||
                          request.rejectReason ||
                          request.reviewNote ||
                          '-'}
                      </TableCell>
                      <TableCell>
                        {formatInvitationDate(request.issuedAt)}
                      </TableCell>
                      {props.includeCash && <TableCell />}
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          </div>
        )}
        {query.isSuccess && (
          <PaginationControls
            page={page}
            pageSize={PAGE_SIZE}
            total={query.data.total}
            onPageChange={setPage}
          />
        )}
        {opened?.actor === actor && props.includeCash && (
          <CashoutUserDetail
            key={opened.id + actor}
            id={opened.id}
            paid={opened.paid}
            onClose={() => setOpened(undefined)}
          />
        )}
      </CardContent>
    </Card>
  )
}

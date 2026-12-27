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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CheckCircle2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'

import { getAdminRebateRequests } from '../../api'
import { requireInvitationData } from '../../api/result'
import { AdminCashoutPolicy } from '../../cashout/admin-policy'
import { CashoutQueue } from '../../cashout/admin-queue'
import {
  useAdminCashouts,
  useCashoutQueue,
} from '../../cashout/use-capabilities'
import { useCashoutActor } from '../../cashout/use-command'
import { getInvitationErrorMessage } from '../../format'
import { useInvitationFeatureStatus } from '../../hooks/use-invitation-feature-status'
import { createApproveAndPayCommand } from '../../payout-command'
import {
  summarizeApproveAndPay,
  type ApproveAndPayCounts,
} from '../../settlement-result'
import type { RebateRequestStatus, RebateRequestKind } from '../../types'
import { PaginationControls } from '../pagination-controls'
import { RebateApprovalTable } from './rebate-approval-table'
import { runRequestAction } from './request-action'
import {
  RequestActionDialog,
  type RebateRequestAction,
} from './request-action-dialog'
import { showSettlementNotice } from './settlement-toast'

const PAGE_SIZE = 20
const REQUESTS_QUERY_KEY = ['kkai', 'invitations', 'admin', 'requests']

export const RebateApprovals = (props: { requestKind?: RebateRequestKind }) => {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const feature = useInvitationFeatureStatus()
  const requestKind = props.requestKind ?? 'ordinary'
  const actor = useCashoutActor()
  const capability = useAdminCashouts(requestKind === 'ordinary')
  const rights = capability.isSuccess ? capability.data : undefined
  const canList =
    requestKind === 'ordinary' &&
    Boolean(
      rights &&
      (rights.canList ??
        (rights.canPay ||
          rights.canReview ||
          rights.canAudit ||
          rights.canReconcile ||
          rights.canClaim))
    )
  const [cashSelected, setCashSelected] = useState(false)
  const cash = canList && cashSelected
  const pending = useCashoutQueue(canList && !cash, 'pending_review', 1)
  const [page, setPage] = useState(1)
  const [status, setStatus] = useState<RebateRequestStatus | 'all'>('pending')
  const [selectedIds, setSelectedIds] = useState<number[]>([])
  const [action, setAction] = useState<RebateRequestAction | null>(null)
  const statusItems = [
    { value: 'all', label: t('All Status') },
    { value: 'pending', label: t('Pending') },
    { value: 'approved', label: t('Approved') },
    { value: 'rejected', label: t('Rejected') },
    { value: 'completed', label: t('Completed') },
  ]
  const query = useQuery({
    queryKey: [...REQUESTS_QUERY_KEY, requestKind, page, status, actor],
    enabled: !cash,
    queryFn: async () => {
      const result = requireInvitationData(
        await getAdminRebateRequests({
          page,
          pageSize: PAGE_SIZE,
          requestKind,
          ...(status === 'all' ? {} : { status }),
        }),
        'Failed to load rebate requests'
      )
      if (
        result.items.some(
          (item) =>
            item.settlementMethod &&
            item.settlementMethod !==
              (requestKind === 'sales' ? 'sales_external' : 'balance')
        )
      ) {
        throw new Error(t('Failed to load rebate requests'))
      }
      return result
    },
  })
  if (query.isError && (action || selectedIds.length > 0)) {
    setAction(null)
    setSelectedIds([])
  }
  const mutation = useMutation({
    mutationFn: runRequestAction,
    onSuccess: async (data, completedAction) => {
      if (
        completedAction.kind === 'approve-pay' ||
        completedAction.kind === 'batch-approve-pay'
      ) {
        showSettlementNotice(
          summarizeApproveAndPay(data as ApproveAndPayCounts),
          t
        )
      } else {
        toast.success(t('Rebate request updated'))
      }
      setAction(null)
      setSelectedIds([])
      await queryClient.invalidateQueries({
        queryKey: ['kkai', 'invitations'],
      })
    },
    onError: (error) =>
      toast.error(
        getInvitationErrorMessage(error, t('Failed to update rebate request'))
      ),
  })
  return (
    <Card>
      <CardHeader className='flex-row flex-wrap items-center justify-between gap-3'>
        <CardTitle>
          {requestKind === 'sales'
            ? t('Sales Rebate Approvals')
            : t('Ordinary Rebate Approvals')}
        </CardTitle>
        {rights?.canConfigure && <AdminCashoutPolicy key={actor} />}
        {canList && (
          <div
            className='flex flex-wrap gap-2'
            role='group'
            aria-label={t('Claim method')}
          >
            {[false, true].map((showCash) => (
              <Button
                type='button'
                key={String(showCash)}
                size='sm'
                variant={cash === showCash ? 'default' : 'outline'}
                aria-pressed={cash === showCash}
                disabled={mutation.isPending}
                onClick={() => {
                  setCashSelected(showCash)
                  setPage(1)
                  setSelectedIds([])
                  setStatus('pending')
                  setAction(null)
                }}
              >
                {showCash ? t('Cashouts') : t('Transfer to Balance')}
                {showCash &&
                  pending.isSuccess &&
                  ` (${pending.data.pendingCount})`}
              </Button>
            ))}
          </div>
        )}
        {!cash && (
          <div className='flex flex-wrap gap-2'>
            {requestKind === 'ordinary' && (
              <Button
                size='sm'
                disabled={
                  !query.isSuccess ||
                  selectedIds.length === 0 ||
                  mutation.isPending
                }
                onClick={() =>
                  setAction({
                    kind: 'batch-approve-pay',
                    requestIds: selectedIds,
                    command: createApproveAndPayCommand('batch'),
                  })
                }
              >
                {t('Approve and Pay')}
                {selectedIds.length > 0 && ` (${selectedIds.length})`}
              </Button>
            )}
            <Select
              items={statusItems}
              value={status}
              onValueChange={(value) => {
                setStatus(value as RebateRequestStatus | 'all')
                setPage(1)
                setSelectedIds([])
              }}
            >
              <SelectTrigger
                className='w-36'
                aria-label={t('Filter by status')}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {statusItems.map((item) => (
                  <SelectItem key={item.value} value={item.value}>
                    {item.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        )}
      </CardHeader>
      {cash ? (
        <CardContent>
          <CashoutQueue key={actor} />
        </CardContent>
      ) : (
        <CardContent>
          {requestKind === 'sales' && !feature.status.settlementEnabled && (
            <p role='status' className='text-muted-foreground mb-3 text-sm'>
              {t('Payout is disabled')}
            </p>
          )}
          {query.isPending && <Skeleton className='h-72 w-full' />}
          {query.isError && (
            <ErrorState
              title={t('Failed to load rebate requests')}
              description={query.error.message}
              onRetry={() => void query.refetch()}
            />
          )}
          {query.isSuccess && query.data.items.length === 0 && (
            <EmptyState
              icon={CheckCircle2}
              title={t('No rebate requests')}
              bordered
            />
          )}
          {query.isSuccess && query.data.items.length > 0 && (
            <RebateApprovalTable
              requests={query.data.items}
              requestKind={requestKind}
              settlementEnabled={feature.status.settlementEnabled === true}
              selectedIds={selectedIds}
              onSelectedIdsChange={setSelectedIds}
              onAction={setAction}
            />
          )}
          {query.isSuccess && (
            <PaginationControls
              page={page}
              pageSize={PAGE_SIZE}
              total={query.data.total}
              onPageChange={setPage}
            />
          )}
        </CardContent>
      )}
      <RequestActionDialog
        action={!cash && query.isSuccess ? action : null}
        pending={mutation.isPending}
        onActionChange={setAction}
        onConfirm={() => query.isSuccess && action && mutation.mutate(action)}
      />
    </Card>
  )
}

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
import { ArrowRightLeft } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import { useAuthStore } from '@/stores/auth-store'

import { getAvailableRebates, requestRebateTransfer } from '../../api'
import { requireInvitationData } from '../../api/result'
import type { CashoutCapabilities } from '../../cashout/api'
import { formatCashoutAmount } from '../../cashout/status'
import { useCashoutPreview } from '../../cashout/use-capabilities'
import { useCashoutActor } from '../../cashout/use-command'
import {
  CashoutApplication,
  CashoutUnavailable,
} from '../../cashout/user-application'
import {
  formatRebateAmount,
  formatSalesAmount,
  getInvitationErrorMessage,
} from '../../format'

export const RebateTransfer = (props: {
  sales?: boolean
  disabled?: boolean
  balanceEnabled?: boolean
  cashEnabled?: boolean
  hasCashHistory?: boolean
  capabilityError?: boolean
  capabilities?: CashoutCapabilities
}) => {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [confirmation, setConfirmation] = useState<{
    amount: number
    recordIds: number[]
    display: string
    cashDisplay?: string
  }>()
  const actor = useCashoutActor()
  const [applying, setApplying] = useState('')
  const balanceEnabled = props.balanceEnabled !== false
  const caps = props.capabilities
  const cashEnabled = props.cashEnabled && !props.sales
  const eligible = Boolean(
    cashEnabled &&
    caps?.canApply &&
    caps.channels.length &&
    caps.notice &&
    caps.noticeVersion
  )
  const preview = useCashoutPreview(eligible)
  const cash = eligible && preview.isSuccess ? preview.data : undefined
  const canApply =
    eligible &&
    Boolean(
      cash && cash.recordCount > 0 && cash.cashMinor > 0 && !cash.reasonCode
    )
  const cashDisplay =
    canApply && cash
      ? formatCashoutAmount(cash.cashMinor, i18n.language)
      : undefined
  const title = props.sales
    ? t('Request Rebate Review')
    : t('Transfer to Balance')
  const availableRebatesKey = [
    'kkai',
    'invitations',
    'available-rebates',
    userId,
  ] as const
  const availableQuery = useQuery({
    refetchInterval: 30_000,
    queryKey: availableRebatesKey,
    enabled: balanceEnabled && Boolean(userId) && !props.disabled,
    queryFn: async ({ signal }) =>
      requireInvitationData(
        await getAvailableRebates(signal),
        'Failed to load available rebates'
      ),
  })
  const sameBatch =
    confirmation &&
    availableQuery.data &&
    confirmation.recordIds.every((id) =>
      availableQuery.data.recordIds.includes(id)
    ) &&
    (confirmation.recordIds.length !== availableQuery.data.recordIds.length ||
      confirmation.amount === availableQuery.data.amount)
  if (
    confirmation &&
    (!availableQuery.isSuccess ||
      props.disabled ||
      !balanceEnabled ||
      !sameBatch)
  ) {
    setConfirmation(undefined)
  }
  const transferMutation = useMutation({
    mutationFn: async () => {
      if (
        props.disabled ||
        !userId ||
        queryClient.getQueryState(availableRebatesKey)?.status !== 'success' ||
        !confirmation ||
        !sameBatch ||
        confirmation.amount <= 0
      ) {
        throw new Error(t('Failed to load available rebates'))
      }
      return requireInvitationData(
        await requestRebateTransfer({
          amount: confirmation.amount,
          rebateRecordIds: confirmation.recordIds,
        }),
        'Failed to submit rebate request'
      )
    },
    onSuccess: async () => {
      setConfirmation(undefined)
      toast.success(t('Rebate request submitted'))
      await queryClient.invalidateQueries({
        queryKey: ['kkai', 'invitations'],
      })
    },
    onError: (error) => {
      toast.error(
        getInvitationErrorMessage(error, t('Failed to submit rebate request'))
      )
    },
  })
  const available = availableQuery.data
  const availableAmount = props.sales
    ? formatSalesAmount(
        available?.amount ?? 0,
        available?.creditCurrency ?? 'legacy_075'
      )
    : formatRebateAmount(available?.amount ?? 0)
  const canTransfer =
    availableQuery.isSuccess &&
    Boolean(available && available.amount > 0 && available.recordIds.length) &&
    !props.disabled &&
    !transferMutation.isPending
  let content: React.ReactNode = <Skeleton className='h-24 w-full' />

  if (props.disabled) {
    content = (
      <p className='text-muted-foreground text-sm'>
        {t('Sales access is inactive. Existing requests remain available.')}
      </p>
    )
  } else if (!balanceEnabled) {
    content = null
  } else if (availableQuery.isError) {
    content = (
      <ErrorState
        title={t('Failed to load available rebates')}
        description={availableQuery.error.message}
        onRetry={() => void availableQuery.refetch()}
      />
    )
  } else if (!availableQuery.isPending) {
    content = (
      <div className='flex flex-col justify-between gap-4 sm:flex-row sm:items-end'>
        <div>
          <div className='text-muted-foreground text-sm'>
            {t('Available Rebate')}
          </div>
          <div className='mt-1 text-3xl font-semibold tabular-nums'>
            {availableAmount}
          </div>
          <div className='text-muted-foreground mt-1 text-sm tabular-nums'>
            {t('{{count}} eligible records', {
              count: available?.recordIds.length ?? 0,
            })}
          </div>
        </div>
      </div>
    )
  }

  let cashInfo
  if (props.capabilityError || (eligible && preview.isError)) {
    cashInfo = (
      <p role='alert'>{t('Cashout information is temporarily unavailable.')}</p>
    )
  } else if (!caps || (eligible && preview.isPending)) {
    cashInfo = <Skeleton className='h-5 w-48' />
  } else if (cashDisplay && cash) {
    cashInfo = (
      <p className='font-medium tabular-nums'>
        {t('{{records}} eligible for cashout · {{amount}}', {
          records: cash.recordCount,
          amount: cashDisplay,
        })}
      </p>
    )
  } else {
    cashInfo = (
      <CashoutUnavailable
        reason={cash?.reasonCode || caps.reasonCode}
        retryAt={cash?.retryAt || caps.retryAt}
      />
    )
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>
          {!props.sales && (cashEnabled || props.hasCashHistory)
            ? t('Claim rebates')
            : title}
        </CardTitle>
      </CardHeader>
      <CardContent className='flex flex-col gap-4 sm:flex-row sm:items-end sm:justify-between'>
        <div className='min-w-0 space-y-2'>
          {content}
          {cashEnabled && (
            <div className='space-y-1 text-sm'>
              {cashInfo}
              {balanceEnabled && (
                <p className='text-muted-foreground'>
                  {t(
                    'Each rebate can be claimed only once, as balance or cash.'
                  )}
                </p>
              )}
            </div>
          )}
        </div>
        <div className='flex flex-wrap gap-2'>
          {cashEnabled && (
            <Button
              variant='outline'
              disabled={!canApply || transferMutation.isPending}
              onClick={() => setApplying(actor)}
            >
              {t('Apply for cashout')}
            </Button>
          )}
          {balanceEnabled && !props.disabled && availableQuery.isSuccess && (
            <Button
              disabled={!canTransfer}
              onClick={() => {
                if (available && canTransfer) {
                  setConfirmation({
                    amount: available.amount,
                    recordIds: [...available.recordIds],
                    display: availableAmount,
                    cashDisplay,
                  })
                }
              }}
            >
              <ArrowRightLeft aria-hidden='true' />
              {title}
            </Button>
          )}
        </div>
      </CardContent>
      {applying === actor && cashEnabled && caps && (
        <CashoutApplication
          key={`${actor}:${caps.policyVersion}:${caps.noticeVersion}`}
          capabilities={caps}
          onClose={() => setApplying('')}
        />
      )}
      <AlertDialog
        open={Boolean(
          confirmation && availableQuery.isSuccess && !props.disabled
        )}
        onOpenChange={(open) => {
          if (!open) setConfirmation(undefined)
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('Confirm rebate request')}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(
                props.sales
                  ? 'Submit {{amount}} for manual review?'
                  : 'Submit {{amount}} to your account balance?',
                {
                  amount: confirmation?.display ?? availableAmount,
                }
              )}
              {cashEnabled && (
                <span className='mt-2 block'>
                  {confirmation?.cashDisplay
                    ? t(
                        'Transferring these rebates forfeits the {{amount}} cashout option.',
                        { amount: confirmation.cashDisplay }
                      )
                    : t(
                        'Rebates transferred to your balance cannot be cashed out later.'
                      )}
                </span>
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('Cancel')}</AlertDialogCancel>
            <AlertDialogAction
              disabled={!canTransfer}
              onClick={(event) => {
                event.preventDefault()
                if (canTransfer) transferMutation.mutate()
              }}
            >
              {transferMutation.isPending ? t('Submitting...') : t('Confirm')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </Card>
  )
}

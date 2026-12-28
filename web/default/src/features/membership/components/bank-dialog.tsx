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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { parseCnyMinor } from '@/features/reseller/money'
import { formatQuota, formatTimestamp } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { confirmMembershipBankTransfer, getMembershipBankOptions } from '../api'
import { formatMembershipPrice } from '../lib'
import type { MembershipBankOptions, MembershipBankRequest } from '../types'

export function MembershipBankDialog(props: {
  userId: number
  onClose: () => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const options = useQuery({
    queryKey: ['membership', 'bank-transfer', props.userId],
    queryFn: () => getMembershipBankOptions(props.userId),
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  })
  const transfer = useMutation({
    mutationFn: (input: MembershipBankRequest) =>
      confirmMembershipBankTransfer(props.userId, input),
    retry: false,
    gcTime: 0,
    onSuccess: (order) => {
      toast.success(t('Membership activated'), { description: order.trade_no })
      props.onClose()
      void client.invalidateQueries({ queryKey: ['membership'] })
    },
    onError: (error) => handleServerError(error, t('Please try again later.')),
  })
  const data = options.data
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !transfer.isPending) props.onClose()
      }}
      title={t('Activate membership')}
      description={t('Corporate bank transfer')}
      contentClassName='sm:max-w-lg'
      showCloseButton={!transfer.isPending}
    >
      {options.isPending && <p role='status'>{t('Loading...')}</p>}
      {options.isError && (
        <div role='alert' className='space-y-3'>
          <p>{getServerErrorMessage(options.error)}</p>
          <Button variant='outline' onClick={() => void options.refetch()}>
            {t('Retry')}
          </Button>
        </div>
      )}
      {!options.isError && data && data.user_id === props.userId && (
        <BankTransferForm
          key={`${data.release_id}-${data.account?.id}-${data.account?.revision}`}
          options={data}
          onConfirm={transfer.mutate}
          pending={transfer.isPending}
          error={transfer.error}
        />
      )}
    </Dialog>
  )
}

function BankTransferForm(props: {
  options: MembershipBankOptions
  onConfirm: (input: MembershipBankRequest) => void
  pending: boolean
  error: unknown
}) {
  const { t, i18n } = useTranslation()
  const data = props.options
  const account = data.account
  const [review, setReview] = useState<MembershipBankRequest | null>(null)
  const [verified, setVerified] = useState(false)
  const [operationId] = useState(() => crypto.randomUUID().replaceAll('-', ''))
  const schema = z.object({
    tier_id: z.string().min(1, t('Required')),
    payer: z.string().trim().min(1, t('Required')).max(128, t('Invalid input')),
    receipt_id: z
      .string()
      .trim()
      .regex(/^[a-zA-Z0-9][a-zA-Z0-9._/-]{3,127}$/, t('Invalid input')),
    amount: z.string(),
  })
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: { tier_id: '', payer: '', receipt_id: '', amount: '' },
  })
  const errors = form.formState.errors
  const selected = useWatch({ control: form.control, name: 'tier_id' })
  const tier = data.tiers.find((item) => item.id === selected)
  const carry = account
    ? Math.max(0, account.amount_total - account.amount_used)
    : 0
  let action = t('Confirm membership purchase')
  if (account && tier) {
    action =
      tier.id === account.tier_id
        ? t('Renew membership')
        : t('Upgrade membership')
  }
  const labels = {
    payer: t('Paying company'),
    receipt_id: t('Bank reference'),
    amount: t('Amount received (CNY)'),
  }
  const onSubmit = form.handleSubmit((values) => {
    const amount = parseCnyMinor(values.amount)
    if (
      !tier ||
      amount === null ||
      amount !== tier.price_minor ||
      amount <= 0
    ) {
      form.setError(
        'amount',
        { message: t('The amount received must match the plan price.') },
        { shouldFocus: true }
      )
      return
    }
    setVerified(false)
    setReview({
      tier_id: tier.id,
      release_id: data.release_id,
      expected_account_id: account?.id ?? 0,
      expected_revision: account?.revision ?? 0,
      amount_minor: amount,
      currency: tier.currency,
      receipt_id: values.receipt_id.toUpperCase(),
      payer: values.payer,
      operation_id: operationId,
      confirmed: true,
    })
  })
  return (
    <div className='space-y-4 text-sm'>
      <div className='bg-muted/50 space-y-1 rounded-lg border p-3 break-all'>
        <p className='font-medium'>
          {data.username} · {t('User ID')} {data.user_id}
        </p>
        {data.email && <p>{data.email}</p>}
        <p>
          {t('Current membership')} ·{' '}
          {data.current_name || t('No active membership')}
        </p>
        {account && (
          <p>
            {t('Expires at')} · {formatTimestamp(account.expires_at)}
          </p>
        )}
      </div>
      {!data.tiers.length && <p role='status'>{t('No plans available')}</p>}
      {!review && data.tiers.length > 0 && (
        <form className='space-y-4' onSubmit={onSubmit}>
          <div className='space-y-2'>
            <Label htmlFor='bank-tier'>{t('Plan')}</Label>
            <NativeSelect
              id='bank-tier'
              className='w-full'
              required
              {...form.register('tier_id')}
            >
              <NativeSelectOption value='' disabled>
                —
              </NativeSelectOption>
              {data.tiers.map((item) => (
                <NativeSelectOption key={item.id} value={item.id}>
                  {item.name} ·{' '}
                  {formatMembershipPrice(
                    item.price_minor,
                    item.currency,
                    i18n.language
                  )}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            {tier && (
              <p className='text-muted-foreground'>
                {t('Included quota')} · {formatQuota(tier.quota)}
              </p>
            )}
          </div>
          {(['payer', 'receipt_id', 'amount'] as const).map((field) => {
            return (
              <div key={field} className='space-y-2'>
                <Label htmlFor={`membership-${field}`}>{labels[field]}</Label>
                <Input
                  id={`membership-${field}`}
                  required
                  autoComplete='off'
                  inputMode={field === 'amount' ? 'decimal' : 'text'}
                  maxLength={field === 'amount' ? 12 : 128}
                  aria-invalid={!!errors[field]}
                  aria-describedby={
                    errors[field] ? `${field}-error` : undefined
                  }
                  {...form.register(field)}
                />
                {errors[field] && (
                  <p
                    id={`${field}-error`}
                    role='alert'
                    className='text-destructive'
                  >
                    {errors[field].message}
                  </p>
                )}
              </div>
            )
          })}
          <Button className='w-full' type='submit'>
            {t('Review transfer')}
          </Button>
        </form>
      )}
      {review && tier && (
        <div className='space-y-4'>
          <dl className='grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 [&_dd]:text-right [&_dd]:font-medium [&_dd]:break-all'>
            <dt>{t('Plan')}</dt>
            <dd>{tier.name}</dd>
            <dt>{t('Paying company')}</dt>
            <dd>{review.payer}</dd>
            <dt>{t('Bank reference')}</dt>
            <dd>{review.receipt_id}</dd>
            <dt>{t('Amount received (CNY)')}</dt>
            <dd>
              {formatMembershipPrice(
                review.amount_minor,
                review.currency,
                i18n.language
              )}
            </dd>
            <dt>{t('Included quota')}</dt>
            <dd>{formatQuota(tier.quota)}</dd>
            {account && (
              <>
                <dt>{t('Estimated carried quota')}</dt>
                <dd>{formatQuota(carry)}</dd>
                <dt>{t('Estimated quota after activation')}</dt>
                <dd>{formatQuota(tier.quota + carry)}</dd>
                <dt>{t('Reserved by requests')}</dt>
                <dd>{formatQuota(account.amount_reserved)}</dd>
              </>
            )}
          </dl>
          <p className='text-muted-foreground'>
            {t('A new 30-day period starts when payment is confirmed.')}
          </p>
          <Label
            htmlFor='bank-deposit-verified'
            className='items-start leading-snug'
          >
            <Checkbox
              id='bank-deposit-verified'
              checked={verified}
              disabled={props.pending}
              onCheckedChange={(value) => setVerified(value === true)}
            />
            {t(
              'I verified the deposit and confirmed it was not credited to the wallet.'
            )}
          </Label>
          {props.error != null && (
            <p role='alert' className='text-destructive'>
              {getServerErrorMessage(props.error)}
            </p>
          )}
          <div className='flex justify-end gap-2'>
            <Button
              variant='outline'
              disabled={props.pending}
              onClick={() => setReview(null)}
            >
              {t('Back')}
            </Button>
            <Button
              disabled={!verified || props.pending}
              onClick={() => props.onConfirm(review)}
            >
              {action}
            </Button>
          </div>
        </div>
      )}
    </div>
  )
}

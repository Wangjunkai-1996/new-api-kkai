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
import { useQuery } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { z } from 'zod'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

import {
  configuredPolicySchema,
  policySchema,
  cashoutPolicyForm,
} from '../lib/cashout-policy'
import { cashoutAdminPath, readCashout } from './api'
import {
  invitationKey,
  useCashoutActor,
  useCashoutCommand,
} from './use-command'

const path = `${cashoutAdminPath}/policy`

export function AdminCashoutPolicy() {
  const { t } = useTranslation()
  const actor = useCashoutActor()
  const [open, setOpen] = useState(false)
  const policy = useQuery({
    queryKey: [...invitationKey, 'cashout-policy', actor],
    queryFn: ({ signal }) => readCashout(path, configuredPolicySchema, signal),
    enabled: open,
    gcTime: 0,
    retry: false,
    meta: { errorToast: false },
  })
  return (
    <>
      <Button size='sm' variant='outline' onClick={() => setOpen(true)}>
        {t('Cashout settings')}
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className='max-h-[90dvh] overflow-y-auto sm:max-w-xl'>
          <DialogHeader>
            <DialogTitle>{t('Cashout settings')}</DialogTitle>
          </DialogHeader>
          {policy.isPending && <p role='status'>{t('Loading...')}</p>}
          {policy.isError && (
            <p role='alert'>
              {t('Cashout information is temporarily unavailable.')}
            </p>
          )}
          {policy.isSuccess && open && (
            <CashoutPolicyForm
              key={actor + policy.data.policyVersion}
              policy={policy.data}
              onClose={() => setOpen(false)}
            />
          )}
        </DialogContent>
      </Dialog>
    </>
  )
}

function CashoutPolicyForm(props: {
  policy: z.infer<typeof configuredPolicySchema>
  onClose: () => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const command = useCashoutCommand({
    admin: true,
    id: 'policy',
    onRefresh: props.onClose,
    onForbidden: props.onClose,
  })
  const { defaults, schema, firstSetup } = cashoutPolicyForm(
    props.policy,
    t(
      'We use your payee name and payment QR code to verify and pay your rebate, reconcile payments and resolve disputes. Only authorized staff can access these details. Please use your own valid code. You can transfer rebates to your balance instead or contact support through a ticket.'
    )
  )
  const form = useForm({
    resolver: zodResolver(schema),
    mode: 'onChange',
    defaultValues: defaults,
  })
  const values = useWatch({ control: form.control })
  const channels = props.policy.installedChannels ?? []
  const unavailable =
    (values.cashoutClaimEnabled || values.rebateCashoutEnabled) &&
    ((!values.alipayCashoutEnabled && !values.wechatCashoutEnabled) ||
      (values.alipayCashoutEnabled && !channels.includes('alipay')) ||
      (values.wechatCashoutEnabled && !channels.includes('wechat')))
  const switches = {
    rebateCashoutEnabled: t('Allow new cashout applications'),
    cashoutClaimEnabled: t('Allow admins to claim payments'),
    wechatCashoutEnabled: t('WeChat Pay'),
    alipayCashoutEnabled: t('Alipay'),
    separateApproval: t('Require separate reviewers and payers'),
  }
  const numbers = {
    minimum: t('Minimum cashout (CNY)'),
    maximum: t('Maximum per cashout (CNY)'),
    daily: t('Daily limit per user (CNY)'),
    hours: t('Application interval (hours)'),
  }
  const { isDirty, isValid, errors } = form.formState
  return (
    <form
      className='grid gap-4'
      onSubmit={form.handleSubmit(async (policy) => {
        if (unavailable || (!firstSetup && !isDirty)) return
        const saved = await command.send(path, policy, policySchema)
        if (saved) {
          toast.success(t('Cashout settings saved'))
          props.onClose()
        }
      })}
    >
      <fieldset
        className='grid gap-3 sm:grid-cols-2'
        disabled={command.blocked}
      >
        {(Object.keys(switches) as (keyof typeof switches)[]).map((field) => (
          <label
            key={field}
            className='flex items-center gap-2 last:col-span-full'
          >
            <input type='checkbox' {...form.register(field)} />
            {switches[field]}
          </label>
        ))}
      </fieldset>
      {unavailable && (
        <p role='alert'>{t('No cashout channel is currently available.')}</p>
      )}
      <fieldset className='grid grid-cols-2 gap-3' disabled={command.blocked}>
        {(Object.keys(numbers) as (keyof typeof numbers)[]).map((field) => (
          <div key={field} className='grid gap-1'>
            <Label htmlFor={id + field}>{numbers[field]}</Label>
            <Input
              type='text'
              inputMode='decimal'
              id={id + field}
              aria-invalid={Boolean(errors[field])}
              required
              {...form.register(field)}
            />
          </div>
        ))}
      </fieldset>
      {(errors.minimum || errors.maximum || errors.daily || errors.hours) && (
        <p role='alert' className='text-destructive text-sm'>
          {t(
            'Use up to two decimals. The minimum must be positive, the per-payment limit at least the minimum, and the daily limit at least the per-payment limit.'
          )}
        </p>
      )}
      <details>
        <summary className='cursor-pointer text-sm font-medium'>
          {t('Collection privacy notice')}
        </summary>
        <Textarea
          className='mt-2 min-h-32'
          aria-label={t('Collection privacy notice')}
          aria-invalid={Boolean(errors.notice)}
          disabled={command.blocked}
          {...form.register('notice')}
        />
      </details>
      {errors.notice && (
        <p role='alert'>{t('Check the collection privacy notice.')}</p>
      )}
      {command.message}
      <Button
        type='submit'
        disabled={
          !isValid ||
          (!firstSetup && !isDirty) ||
          command.blocked ||
          unavailable
        }
      >
        {t('Save')}
      </Button>
    </form>
  )
}

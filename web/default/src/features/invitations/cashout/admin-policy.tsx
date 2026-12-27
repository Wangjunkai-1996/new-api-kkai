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
import { z } from 'zod'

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

import { cashoutAdminPath, readCashout } from './api'
import {
  invitationKey,
  useCashoutActor,
  useCashoutCommand,
} from './use-command'

const policySchema = z.object({
  rebateCashoutEnabled: z.boolean(),
  wechatCashoutEnabled: z.boolean(),
  alipayCashoutEnabled: z.boolean(),
  cashoutClaimEnabled: z.boolean(),
  separateApproval: z.boolean(),
  policyVersion: z.string().regex(/^[1-9]\d*$/),
  noticeVersion: z.string(),
  notice: z.string(),
  minMinor: z.number().int().nonnegative(),
  maxMinor: z.number().int().nonnegative(),
  dailyMinor: z.number().int().nonnegative(),
  intervalSeconds: z.number().int().nonnegative(),
})
const configuredPolicySchema = policySchema.extend({
  installedChannels: z.array(z.enum(['wechat', 'alipay'])).optional(),
})
const editedPolicy = policySchema.refine(
  (value) =>
    value.minMinor > 0 &&
    value.maxMinor >= value.minMinor &&
    value.dailyMinor >= value.maxMinor &&
    /^[a-zA-Z0-9_-]{1,64}$/.test(value.noticeVersion) &&
    value.notice.trim().length > 0 &&
    new TextEncoder().encode(value.notice).length <= 8000 &&
    Number.isSafeInteger(Number(value.policyVersion)) &&
    (!(value.rebateCashoutEnabled || value.cashoutClaimEnabled) ||
      value.wechatCashoutEnabled ||
      value.alipayCashoutEnabled)
)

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
        <DialogContent className='sm:max-w-xl'>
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
  const { installedChannels = [], ...initialPolicy } = props.policy
  const command = useCashoutCommand({
    admin: true,
    id: 'policy',
    onRefresh: props.onClose,
    onForbidden: props.onClose,
  })
  const form = useForm<z.infer<typeof policySchema>>({
    resolver: zodResolver(editedPolicy),
    mode: 'onChange',
    defaultValues: initialPolicy,
  })
  const values = useWatch({ control: form.control })
  const sameVersion =
    values.notice !== props.policy.notice &&
    values.noticeVersion === props.policy.noticeVersion
  const unavailable =
    (values.cashoutClaimEnabled || values.rebateCashoutEnabled) &&
    ((values.alipayCashoutEnabled && !installedChannels.includes('alipay')) ||
      (values.wechatCashoutEnabled && !installedChannels.includes('wechat')))
  const switches = {
    rebateCashoutEnabled: t('Allow new cashout applications'),
    wechatCashoutEnabled: t('WeChat Pay'),
    alipayCashoutEnabled: t('Alipay'),
    cashoutClaimEnabled: t('Allow new payment claims'),
    separateApproval: t('Require separate reviewers and payers'),
  }
  const numbers = {
    minMinor: t('Minimum (fen)'),
    maxMinor: t('Maximum per cashout (fen)'),
    dailyMinor: t('Daily maximum (fen)'),
    intervalSeconds: t('Application interval (seconds)'),
  }
  return (
    <form
      className='grid gap-3'
      onSubmit={form.handleSubmit(async (policy) => {
        if (unavailable || sameVersion) return
        const { policyVersion, ...values } = policy
        const saved = await command.send(
          path,
          { ...values, expectedVersion: Number(policyVersion) },
          policySchema
        )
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
          <label key={field} className='flex items-center gap-2'>
            <input type='checkbox' {...form.register(field)} />
            {switches[field]}
          </label>
        ))}
        {(Object.keys(numbers) as (keyof typeof numbers)[]).map((field) => (
          <div key={field} className='grid gap-1'>
            <Label htmlFor={id + field}>{numbers[field]}</Label>
            <Input
              type='number'
              id={id + field}
              step={1}
              min={field === 'intervalSeconds' ? 0 : 1}
              required
              {...form.register(field, { valueAsNumber: true })}
            />
          </div>
        ))}
      </fieldset>
      <Label htmlFor={`${id}-version`}>{t('Notice version')}</Label>
      <Input
        id={`${id}-version`}
        required
        maxLength={64}
        disabled={command.blocked}
        {...form.register('noticeVersion')}
      />
      <Label htmlFor={`${id}-notice`}>{t('Collection privacy notice')}</Label>
      <Textarea
        id={`${id}-notice`}
        required
        disabled={command.blocked}
        {...form.register('notice')}
      />
      {sameVersion && (
        <p role='alert'>
          {t('Update the notice version when changing its contents.')}
        </p>
      )}
      {(!form.formState.isValid || unavailable) && (
        <p role='alert'>
          {t(
            'Enable a supported channel and provide a notice, a version and valid cashout limits.'
          )}
        </p>
      )}
      {command.message}
      <Button
        type='submit'
        disabled={
          !form.formState.isValid ||
          !form.formState.isDirty ||
          command.blocked ||
          unavailable ||
          sameVersion
        }
      >
        {t('Save')}
      </Button>
    </form>
  )
}

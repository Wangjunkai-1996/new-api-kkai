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
import { useId, useState } from 'react'
import { useWatch, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import type { CashoutDetail } from './api'
import { PrivateImage } from './image'
import { formatCashoutAmount } from './status'

const receiptSchema = z.object({
  transactionId: z.string().trim().min(1).max(128),
  receiptNo: z.string().trim().min(1).max(128),
  amount: z.string().regex(/^(0|[1-9]\d{0,13})(?:\.\d{1,2})?$/),
  paidAt: z
    .string()
    .refine(
      (value) =>
        Number.isFinite(Date.parse(value)) && Date.parse(value) <= Date.now()
    ),
  accountConfirmed: z.boolean().refine((value) => value),
})

function cashoutPaidMinor(value: string): number | undefined {
  if (!receiptSchema.shape.amount.safeParse(value).success) return
  const [whole, cents = ''] = value.split('.')
  const amount = Number(whole) * 100 + Number(cents.padEnd(2, '0'))
  return amount > 0 && Number.isSafeInteger(amount) ? amount : undefined
}

export function AdminCashoutReceipt(props: {
  detail: CashoutDetail
  path: string
  disabled: boolean
  onSubmit: (data: object) => void
}) {
  const { t, i18n } = useTranslation()
  const prefix = useId()
  const [proofVisible, setProofVisible] = useState(false)
  const form = useForm<z.infer<typeof receiptSchema>>({
    resolver: zodResolver(receiptSchema),
    mode: 'onChange',
    defaultValues: {
      transactionId: '',
      receiptNo: '',
      amount: '',
      paidAt: '',
      accountConfirmed: false,
    },
  })
  const { detail } = props
  const amount = useWatch({ control: form.control, name: 'amount' })
  const matches = cashoutPaidMinor(amount) === detail.cashMinor
  const fields = {
    transactionId: t('Transaction ID'),
    receiptNo: t('Internal receipt number'),
    amount: t('Amount paid (CNY)'),
    paidAt: t('Actual payment time'),
  }
  return (
    <form
      className='grid min-w-0 gap-3'
      onSubmit={form.handleSubmit((data) => {
        const paidMinor = cashoutPaidMinor(data.amount)
        if (
          !matches ||
          !proofVisible ||
          paidMinor !== detail.cashMinor ||
          props.disabled ||
          !detail.proofId ||
          !detail.proofVersion
        ) {
          return
        }
        props.onSubmit({
          proofId: detail.proofId,
          proofVersion: detail.proofVersion,
          transactionId: data.transactionId,
          receiptNo: data.receiptNo,
          paidMinor,
          paidAt: new Date(data.paidAt).toISOString(),
          accountConfirmed: data.accountConfirmed,
        })
      })}
    >
      <h3 className='font-semibold'>{t('Record payment receipt')}</h3>
      <PrivateImage
        path={`${props.path}/proofs/current`}
        label={t('Original payment screenshot')}
        onReady={() => setProofVisible(true)}
        onError={() => setProofVisible(false)}
      />
      {(Object.keys(fields) as (keyof typeof fields)[]).map((key) => (
        <div className='grid min-w-0 gap-1.5' key={key}>
          <Label htmlFor={prefix + key}>{fields[key]}</Label>
          <Input
            {...form.register(key)}
            id={prefix + key}
            type={key === 'paidAt' ? 'datetime-local' : 'text'}
            step={key === 'paidAt' ? 1 : undefined}
            inputMode={key === 'amount' ? 'decimal' : undefined}
            autoComplete='off'
            required
            disabled={props.disabled}
            aria-invalid={Boolean(form.formState.errors[key])}
            aria-describedby={`${prefix + key}-info`}
          />
          <div
            id={`${prefix + key}-info`}
            className='text-muted-foreground text-xs'
          >
            {key === 'paidAt' && (
              <p>{Intl.DateTimeFormat().resolvedOptions().timeZone}</p>
            )}
            {key === 'amount' && amount && !matches && (
              <p role='alert' className='text-destructive'>
                {t(
                  'The payment must match {{amount}}. Reconcile any difference.',
                  {
                    amount: formatCashoutAmount(
                      detail.cashMinor,
                      i18n.language
                    ),
                  }
                )}
              </p>
            )}
            {form.formState.errors[key] && (
              <p role='alert' className='text-destructive'>
                {t('Check this field.')}
              </p>
            )}
          </div>
        </div>
      ))}
      <label className='flex items-start gap-2'>
        <input
          type='checkbox'
          required
          className='mt-1'
          disabled={props.disabled}
          {...form.register('accountConfirmed')}
        />
        {t(
          'I verified the payment account, payee, successful transaction and screenshot against the channel statement.'
        )}
      </label>
      <Button
        type='submit'
        disabled={
          !form.formState.isValid || !proofVisible || !matches || props.disabled
        }
      >
        {t('Record payment receipt')}
      </Button>
    </form>
  )
}

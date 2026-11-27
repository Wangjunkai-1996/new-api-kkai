import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { useWalletPaymentIdentity } from '../hooks/use-wallet-payment-flow'
import { formatPaymentMoney } from '../lib/payment-flow'

const activitySchema = z.object({
  items: z
    .array(
      z.object({
        id: z.union([z.string(), z.number().int().safe()]),
        kind: z.string(),
        quota: z.string().regex(/^-?\d+$/),
        created_at: z.number().int(),
        amount: z
          .object({
            amount_minor: z.string().regex(/^\d+$/),
            currency: z.string(),
            exponent: z.number().int().min(0).max(6),
          })
          .nullish(),
      })
    )
    .nullable(),
  total: z.number().int().nonnegative(),
})
const activityLabels: Record<string, string> = {
  refund_hold: 'Wallet refund hold',
  refund_paid: 'Refunded',
  refund_release: 'Refund hold released',
  rebate_hold: 'Referral rebate on hold',
  rebate_return: 'Referral rebate returned after a customer refund',
  rebate_release: 'Referral rebate hold released',
}
export function WalletRefundActivity() {
  const { t, i18n } = useTranslation()
  const identity = useWalletPaymentIdentity()
  const [open, setOpen] = useState(false)
  const [page, setPage] = useState(1)
  const activity = useQuery({
    queryKey: ['wallet-refund-activity', ...identity, page],
    enabled: open && identity[1] === 0 && !!identity[2],
    retry: false,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const result = await api.get('/api/user/topup/refund-activity', {
        params: { p: page, page_size: 10 },
        signal,
      })
      return activitySchema.parse(requireServerSuccess(result.data).data)
    },
  })
  if (identity[1] !== 0 || !identity[2]) return null
  return (
    <details
      className='bg-card rounded-md border p-4'
      onToggle={(e) => setOpen(e.currentTarget.open)}
    >
      <summary className='cursor-pointer font-medium'>
        {t('Refund activity')}
      </summary>
      {open && (
        <div className='mt-2 space-y-2' aria-live='polite'>
          {activity.isLoading && <p>{t('Loading...')}</p>}
          {activity.isError && (
            <p>
              {t('Failed to load data')}{' '}
              <Button variant='link' onClick={() => void activity.refetch()}>
                {t('Retry')}
              </Button>
            </p>
          )}
          {activity.isSuccess && !activity.data?.items?.length && (
            <p>{t('No records')}</p>
          )}
          {activity.data?.items?.map((r) => (
            <p key={r.id} className='border-t py-2 break-words'>
              {t(activityLabels[r.kind] ?? 'Wallet balance change')} ·{' '}
              {r.kind === 'rebate_hold' ? r.quota.replace(/^-/, '') : r.quota}{' '}
              {t('Quota units')}{' '}
              {r.amount && formatPaymentMoney(r.amount, i18n.language)}
              <br />
              <small>
                {new Date(r.created_at * 1000).toLocaleString(
                  toIntlLocale(i18n.language),
                  { timeZoneName: 'short' }
                )}{' '}
                · {r.id}
              </small>
            </p>
          ))}
          {(page > 1 || (activity.data?.total ?? 0) > 10) && (
            <div className='flex gap-2'>
              <Button
                variant='outline'
                disabled={page === 1}
                onClick={() => setPage(page - 1)}
              >
                {t('Previous')}
              </Button>
              <Button
                variant='outline'
                disabled={page * 10 >= (activity.data?.total ?? 0)}
                onClick={() => setPage(page + 1)}
              >
                {t('Next')}
              </Button>
            </div>
          )}
        </div>
      )}
    </details>
  )
}

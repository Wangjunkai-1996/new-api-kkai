import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  campaignPreset,
  formatYuan,
  parseYuan,
} from '@/features/wallet/lib/campaign'
import { useDebounce } from '@/hooks/use-debounce'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { useSystemOptions } from '../hooks/use-system-options'
import { useUpdateOption } from '../hooks/use-update-option'
import type { SystemOptionsResponse } from '../types'
import { parseAlipayBonusOption } from './alipay-bonus-config'
import {
  schema,
  beijingTime,
  campaignSettings,
  type Draft,
} from './topup-campaign-config'

const key = 'payment_setting.topup_campaign'
function parseOption(raw?: string): unknown {
  try {
    return JSON.parse(raw ?? '')
  } catch {
    return null
  }
}

export function TopupCampaignEditor(props: {
  options: SystemOptionsResponse
  raw: string
  canEdit: boolean
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [baseline, setBaseline] = useState(props.raw)
  const options = props.options.data
  const saved = schema.safeParse(parseOption(open ? baseline : props.raw)).data
  const channels =
    z
      .array(z.object({ name: z.string(), type: z.string() }))
      .safeParse(
        parseOption(options.find((o) => o.key === 'PayMethods')?.value)
      )
      .data?.filter(
        (m) => !['stripe', 'creem', 'waffo', 'waffo_pancake'].includes(m.type)
      ) ?? []
  const discounts = z
    .record(z.string(), z.number())
    .safeParse(
      parseOption(
        options.find((o) => o.key === 'payment_setting.amount_discount')?.value
      )
    ).data
  const bonus = parseAlipayBonusOption(
    options.find((o) => o.key === 'payment_setting.alipay_topup_bonus')?.value
  )
  const { register, control, reset, setValue } = useForm<Draft>()
  const draft = useWatch({ control })
  const config = open ? campaignSettings(draft) : undefined
  const [trial, setTrial] = useState('85')
  const amount = parseYuan(trial)
  const amounts = [
    ...new Set([
      100,
      8500,
      10000,
      ...(config?.presets ?? []),
      ...(amount && amount >= 100 && amount <= 99999999 ? [amount] : []),
    ]),
  ]
  const signature = config
    ? JSON.stringify({ rate_bps: config.rate_bps, amounts })
    : ''
  const previewKey = useDebounce(signature, 300)
  const preview = useQuery({
    queryKey: ['topup-campaign-preview', previewKey],
    enabled: open && !!previewKey && signature === previewKey,
    queryFn: async ({ signal }) => {
      const response = await api.post(
        '/api/option/topup_campaign/preview',
        JSON.parse(previewKey),
        { signal }
      )
      requireServerSuccess(response.data)
      return z
        .record(z.string(), z.array(campaignPreset))
        .parse(response.data.data)
    },
    retry: false,
    staleTime: 0,
  })
  const { refetch, dataUpdatedAt } = useSystemOptions(false)
  const [clock, setClock] = useState(Date.now)
  const serverTime = props.options.topup_campaign_server_time
  const offset =
    serverTime && dataUpdatedAt ? serverTime * 1000 - dataUpdatedAt : 0
  const now = (Math.max(clock, dataUpdatedAt) + offset) / 1000
  let nextBoundary: number | undefined
  let status = t('Disabled')
  if (saved?.enabled) {
    if (now < saved.starts_at) {
      status = t('Not Started')
      nextBoundary = saved.starts_at
    } else if (now < saved.ends_at) {
      status = t('Ongoing')
      nextBoundary = saved.ends_at
    } else {
      status = t('Ended')
    }
  }
  useEffect(() => {
    if (!nextBoundary) return
    const delay = nextBoundary * 1000 - offset - Date.now()
    const timer = window.setTimeout(
      () => setClock(Date.now()),
      Math.min(2_147_483_647, Math.max(1, delay))
    )
    return () => window.clearTimeout(timer)
  }, [nextBoundary, offset, clock])
  const update = useUpdateOption()
  const client = useQueryClient()
  const [saving, setSaving] = useState(false)
  const ready =
    signature === previewKey && preview.isSuccess && !preview.isFetching
  const save = async (value: z.infer<typeof schema>, original: string) => {
    if (!props.canEdit || saving) return
    setSaving(true)
    try {
      const latest = await refetch()
      if (
        !latest.isSuccess ||
        latest.data?.data.find((o) => o.key === key)?.value !== original
      ) {
        toast.error(t('Settings changed. Reopen the editor and try again.'))
        return
      }
      await update.mutateAsync({ key, value: JSON.stringify(value) })
      setOpen(false)
      void client.invalidateQueries({ queryKey: ['wallet-payment'] })
    } catch {
      // The shared option mutation reports errors without discarding the draft.
    } finally {
      setSaving(false)
    }
  }
  const edit = () => {
    setBaseline(props.raw)
    reset({
      enabled: saved?.enabled ?? false,
      name: saved?.name ?? '',
      start: saved ? beijingTime(saved.starts_at) : '',
      end: saved ? beijingTime(saved.ends_at) : '',
      rate: String((saved?.rate_bps ?? 8500) / 100),
      minimum: String((saved?.min_minor ?? 100) / 100),
      presets:
        saved?.presets.map((v) => v / 100).join(', ') ??
        '1, 10, 50, 85, 100, 170, 425, 850',
      methods: (saved?.methods ?? ['alipay']).filter((type) =>
        channels.some((m) => m.type === type)
      ),
    })
    setOpen(true)
  }
  const betterDiscount =
    !!config &&
    Object.values(discounts ?? {}).some(
      (rate) => rate > 0 && rate * 10000 < config.rate_bps
    )
  const betterBonus =
    !!config &&
    config.methods.includes('alipay') &&
    bonus?.enabled &&
    bonus.rows.some(
      (row) => config.rate_bps * (1 + Number(row.percent) / 100) > 10000
    )
  const invalidMethod =
    config?.enabled &&
    config.methods.some((method) => !channels.some((m) => m.type === method))
  return (
    <section className='space-y-3 border-t pt-4'>
      <h3 className='text-lg font-medium'>{t('Limited-time top-up')}</h3>
      <p className='text-muted-foreground text-sm'>
        {t(
          'Main site only. Replaces daily discounts and bonuses on selected channels. Existing orders keep their terms.'
        )}
      </p>
      {saved ? (
        <p className='text-sm'>
          {saved.name} ·{' '}
          {t('{{rate}}% of regular price', { rate: saved.rate_bps / 100 })} ·{' '}
          <span role='status' className='font-medium'>
            {status}
          </span>{' '}
          · {beijingTime(saved.starts_at).replace('T', ' ')} –{' '}
          {beijingTime(saved.ends_at).replace('T', ' ')} (UTC+8)
        </p>
      ) : (
        <p role='alert'>
          {t('Check the campaign dates, channels and amounts.')}
        </p>
      )}
      <div className='flex flex-wrap gap-2'>
        <Button
          type='button'
          variant='outline'
          disabled={!props.canEdit || saving}
          onClick={edit}
        >
          {t('Edit')}
        </Button>
        {saved && nextBoundary !== undefined && (
          <Button
            type='button'
            variant='destructive'
            disabled={!props.canEdit || saving}
            onClick={() => void save({ ...saved, enabled: false }, props.raw)}
          >
            {t('Pause campaign')}
          </Button>
        )}
      </div>
      <Dialog
        open={open}
        onOpenChange={(value) => {
          if (!saving) setOpen(value)
        }}
        title={t('Limited-time top-up')}
        description={t(
          'Beijing time (UTC+8). The end time is exclusive. Confirm the minimum with your payment provider before enabling.'
        )}
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              disabled={saving}
              onClick={() => setOpen(false)}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              disabled={
                !config ||
                saving ||
                !props.canEdit ||
                invalidMethod ||
                (config.enabled && !ready)
              }
              onClick={() => {
                if (config) void save(config, baseline)
              }}
            >
              {t('Save changes')}
            </Button>
          </>
        }
      >
        <div className='grid gap-4 text-sm sm:grid-cols-2'>
          <label>
            {t('Name')}
            <Input {...register('name')} />
          </label>
          <label className='flex items-center gap-2'>
            <input type='checkbox' {...register('enabled')} />
            {t('Enable campaign')}
          </label>
          <label>
            {t('Start Time')}
            <Input type='datetime-local' {...register('start')} />
          </label>
          <label>
            {t('End Time')}
            <Input type='datetime-local' {...register('end')} />
          </label>
          <label>
            {t('Price as % of regular price')}
            <Input inputMode='decimal' {...register('rate')} />
          </label>
          <label>
            {t('Minimum payment (CNY)')}
            <Input inputMode='decimal' {...register('minimum')} />
          </label>
          <label className='sm:col-span-2'>
            {t('Preset amounts in CNY, ascending and comma-separated')}
            <Input {...register('presets')} />
          </label>
          <fieldset className='flex flex-wrap gap-3 sm:col-span-2'>
            <legend>{t('Payment methods')}</legend>
            {channels.map((m) => (
              <label key={m.type} className='flex items-center gap-2'>
                <input
                  type='checkbox'
                  value={m.type}
                  checked={draft.methods?.includes(m.type) ?? false}
                  onChange={(event) => {
                    const current = draft.methods ?? []
                    setValue(
                      'methods',
                      event.target.checked
                        ? [...current, m.type]
                        : current.filter((type) => type !== m.type)
                    )
                  }}
                />
                {m.name}
              </label>
            ))}
          </fieldset>
          {(!config || invalidMethod) && (
            <p className='text-destructive sm:col-span-2' role='alert'>
              {t('Check the campaign dates, channels and amounts.')}
            </p>
          )}
          {(betterBonus || betterDiscount) && (
            <p
              className='text-amber-800 sm:col-span-2 dark:text-amber-300'
              role='alert'
            >
              {t(
                'Some daily offers are better. Check the discount before enabling.'
              )}
            </p>
          )}
          <label>
            {t('Preview')} (CNY)
            <Input
              inputMode='decimal'
              value={trial}
              onChange={(e) => setTrial(e.target.value)}
            />
          </label>
          {signature === previewKey && preview.isError && (
            <p role='alert'>
              {t(
                'We could not obtain a valid payment quote. Please try again.'
              )}
            </p>
          )}
          {ready && preview.data && (
            <div className='overflow-x-auto sm:col-span-2'>
              <table className='w-full text-left text-xs tabular-nums'>
                <thead>
                  <tr>
                    <th className='p-2'>{t('Group')}</th>
                    {amounts.map((n) => (
                      <th className='p-2' key={n}>
                        {formatYuan(n, true)}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {Object.entries(preview.data).map(([group, items]) => (
                    <tr className='border-t' key={group}>
                      <th className='p-2'>{group}</th>
                      {items.map((p) => (
                        <td
                          className='p-2 whitespace-nowrap'
                          key={p.paid_minor}
                        >
                          {p.credit.amount} {p.credit.unit}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </Dialog>
    </section>
  )
}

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

import { nanoid } from 'nanoid'
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import {
  cashoutCreatedSchema,
  cashoutProfileSchema,
  cashoutUserPath,
  cashQuoteSchema,
  type CashoutCapabilities,
  type CashoutChannel,
  type CashoutProfile,
  type CashQuote,
} from './api'
import { ImageInput } from './image'
import {
  cashoutChannelLabels,
  cashoutReasonLabel,
  formatCashoutAmount,
  formatCashoutTime,
} from './status'
import { useCashoutCommand, useHidePrivateView } from './use-command'

const applicationForm = z.object({
  name: z
    .string()
    .trim()
    .regex(/^\p{L}[\p{L}\p{M} ·・'-]*$/u)
    .refine(
      (value) =>
        [...value].length <= 64 && (value.match(/\p{L}/gu)?.length ?? 0) >= 2
    ),
  channel: z.enum(['wechat', 'alipay']),
  file: z.instanceof(File),
  consent: z.literal(true),
})

export function CashoutApplication(props: {
  capabilities: CashoutCapabilities
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const id = useId()
  const [quote, setQuote] = useState<CashQuote>()
  const [profile, setProfile] = useState<CashoutProfile>()
  const [channel, setChannel] = useState<CashoutChannel>()
  const [name, setName] = useState('')
  const [file, setFile] = useState<File>()
  const [consent, setConsent] = useState(false)
  const [completed, setCompleted] = useState('')
  const [time, setTime] = useState(Date.now)
  const [loadingQuote, setLoadingQuote] = useState(false)
  const quoteRequested = useRef(false)
  const uploadKey = useRef(nanoid())
  const labelMoney = (value: number) =>
    formatCashoutAmount(value, i18n.language)
  const command = useCashoutCommand({
    onRecovered: (result) => {
      const restored = cashoutCreatedSchema.safeParse(result)
      if (restored.success) {
        setCompleted(restored.data.cashoutId)
        setName('')
        setFile(undefined)
      }
    },
    onRefresh: () => {
      setQuote(undefined)
      setProfile(undefined)
    },
    onForbidden: props.onClose,
  })
  useHidePrivateView(props.onClose)

  useEffect(() => {
    const interval = window.setInterval(() => setTime(Date.now()), 1000)
    return () => window.clearInterval(interval)
  }, [])
  const loadQuote = async () => {
    uploadKey.current = nanoid()
    setConsent(false)
    setFile(undefined)
    setProfile(undefined)
    setQuote(undefined)
    setLoadingQuote(true)
    try {
      const data = await command.send(
        `${cashoutUserPath}/quotes`,
        {},
        cashQuoteSchema,
        { temporary: true }
      )
      if (data) {
        const available = data.channels.filter((item) =>
          props.capabilities.channels.includes(item)
        )
        setTime(Date.now())
        setQuote({ ...data, channels: available })
        setChannel(available[0])
      }
    } finally {
      setLoadingQuote(false)
    }
  }
  useEffect(() => {
    if (
      quoteRequested.current ||
      completed ||
      command.blocked ||
      !props.capabilities.canApply
    ) {
      return
    }
    quoteRequested.current = true
    void loadQuote()
  })
  const expired = Boolean(quote && Date.parse(quote.expiresAt) <= time)
  const profileExpired = Boolean(
    profile?.expiresAt && Date.parse(profile.expiresAt) <= time
  )
  const form = applicationForm.safeParse({ name, channel, file, consent })
  const invalidName = Boolean(
    name && !applicationForm.shape.name.safeParse(name).success
  )
  const validQuote = Boolean(
    quote &&
    props.capabilities.canApply &&
    props.capabilities.notice &&
    props.capabilities.noticeVersion &&
    channel &&
    props.capabilities.channels.includes(channel) &&
    quote.channels.length &&
    quote.policyVersion === props.capabilities.policyVersion
  )
  const invalidateProfile = () => {
    uploadKey.current = nanoid()
    setProfile(undefined)
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !command.busy) props.onClose()
      }}
    >
      <DialogContent className='sm:max-w-lg'>
        <DialogHeader>
          <DialogTitle>{t('Apply for cashout')}</DialogTitle>
          <DialogDescription>
            {t(
              'Cash out all currently eligible rebates. Each rebate may be claimed only once.'
            )}
          </DialogDescription>
        </DialogHeader>
        {command.message}
        {completed && (
          <div role='status' className='space-y-2'>
            <p>{t('Cashout application submitted')}</p>
            <p className='break-all'>
              {t('Application ID')} {completed}
            </p>
            <Button onClick={props.onClose}>{t('Done')}</Button>
          </div>
        )}
        {!completed && (!quote || expired || profileExpired || !validQuote) && (
          <div className='space-y-2'>
            {expired || profileExpired ? (
              <p role='alert'>{t('Quote expired')}</p>
            ) : null}
            {loadingQuote || command.busy ? (
              <p role='status'>{t('Loading...')}</p>
            ) : (
              <Button
                type='button'
                variant='outline'
                disabled={command.blocked || !props.capabilities.canApply}
                onClick={() => void loadQuote()}
              >
                {t('Refresh cashout quote')}
              </Button>
            )}
          </div>
        )}
        {!completed && quote && !expired && !profileExpired && (
          <div className='grid min-w-0 gap-4'>
            <dl className='grid grid-cols-[1fr_auto] gap-2 rounded-md border p-3 tabular-nums'>
              <dt>{t('Eligible records')}</dt>
              <dd>{quote.recordCount}</dd>
              <dt>{t('Rebate credits reserved')}</dt>
              <dd>{quote.creditDisplay}</dd>
              <dt>{t('Gross cashout')}</dt>
              <dd>{labelMoney(quote.grossMinor)}</dd>
              <dt>{t('Deductions')}</dt>
              <dd>{labelMoney(quote.deductionMinor)}</dd>
              <dt className='font-semibold'>{t('Amount to receive')}</dt>
              <dd className='font-semibold'>{labelMoney(quote.cashMinor)}</dd>
              <dt>{t('Quote valid until')}</dt>
              <dd>{formatCashoutTime(quote.expiresAt)}</dd>
            </dl>
            {!validQuote && (
              <p role='alert'>
                {t(
                  'The cashout quote changed. Review the new amount before continuing.'
                )}
              </p>
            )}
            {validQuote && profile && channel && (
              <div className='space-y-4'>
                <dl className='grid grid-cols-[1fr_auto] gap-2'>
                  <dt>{t('Collection channel')}</dt>
                  <dd>{t(cashoutChannelLabels[channel])}</dd>
                  <dt>{t('Payee name')}</dt>
                  <dd>{profile.payeeNameMasked}</dd>
                </dl>
                <div className='flex flex-wrap justify-end gap-2'>
                  <Button
                    type='button'
                    variant='outline'
                    disabled={command.blocked}
                    onClick={invalidateProfile}
                  >
                    {t('Edit collection details')}
                  </Button>
                  <Button
                    type='button'
                    disabled={command.blocked}
                    onClick={async () => {
                      if (
                        command.blocked ||
                        (profile.expiresAt &&
                          Date.parse(profile.expiresAt) <= Date.now()) ||
                        Date.parse(quote.expiresAt) <= Date.now()
                      ) {
                        return
                      }
                      const result = await command.send(
                        cashoutUserPath,
                        {
                          quoteId: quote.quoteId,
                          quoteVersion: quote.quoteVersion,
                          profileId: profile.profileId,
                          profileVersion: profile.profileVersion,
                          channel,
                          policyVersion: quote.policyVersion,
                        },
                        cashoutCreatedSchema
                      )
                      if (result) {
                        setCompleted(result.cashoutId)
                        setName('')
                        setFile(undefined)
                        setProfile(undefined)
                      }
                    }}
                  >
                    {t('Confirm cashout application')}
                  </Button>
                </div>
              </div>
            )}
            {validQuote && !profile && (
              <form
                className='grid gap-3'
                onSubmit={async (event) => {
                  event.preventDefault()
                  if (
                    !form.success ||
                    command.blocked ||
                    Date.parse(quote.expiresAt) <= Date.now()
                  ) {
                    return
                  }
                  const data = new FormData()
                  data.set('quoteId', quote.quoteId)
                  data.set('quoteVersion', String(quote.quoteVersion))
                  data.set('channel', form.data.channel)
                  data.set('payeeName', form.data.name)
                  data.set('file', form.data.file)
                  data.set('consent', 'true')
                  data.set('noticeVersion', props.capabilities.noticeVersion)
                  const result = await command.send(
                    `${cashoutUserPath}/collection-profiles`,
                    data,
                    cashoutProfileSchema,
                    { key: uploadKey.current, temporary: true }
                  )
                  if (result) {
                    setProfile(result)
                    setName('')
                    setFile(undefined)
                    setConsent(false)
                  }
                }}
              >
                <div className='grid gap-2'>
                  <Label htmlFor={`${id}-channel`}>
                    {t('Collection channel')}
                  </Label>
                  <select
                    id={`${id}-channel`}
                    value={channel}
                    disabled={command.blocked}
                    onChange={(event) => {
                      const next = quote.channels.find(
                        (item) => item === event.target.value
                      )
                      setChannel(next)
                      setFile(undefined)
                      setConsent(false)
                      invalidateProfile()
                    }}
                    className='bg-background rounded-md border p-2'
                  >
                    {quote.channels.map((item) => (
                      <option key={item} value={item}>
                        {t(cashoutChannelLabels[item])}
                      </option>
                    ))}
                  </select>
                </div>
                <div className='grid gap-2'>
                  <Label htmlFor={`${id}-name`}>{t('Payee name')}</Label>
                  <Input
                    id={`${id}-name`}
                    required
                    maxLength={128}
                    aria-invalid={invalidName}
                    aria-describedby={`${id}-name-hint`}
                    autoComplete='off'
                    value={name}
                    disabled={command.blocked}
                    onChange={(event) => {
                      setName(event.target.value)
                      invalidateProfile()
                    }}
                  />
                  <p
                    className='text-muted-foreground text-xs'
                    id={`${id}-name-hint`}
                  >
                    {invalidName
                      ? t(
                          'Use at least two letters and up to 64 characters. Do not include numbers.'
                        )
                      : t('Use the name on your own collection account.')}
                  </p>
                </div>
                <ImageInput
                  key={channel}
                  id={`${id}-qr`}
                  label={t('Collection QR code')}
                  disabled={command.blocked}
                  onSelect={(next) => {
                    setFile(next)
                    invalidateProfile()
                  }}
                />
                <p className='text-muted-foreground text-xs'>
                  {t(
                    'Upload your own collection code. Do not upload a payment code, login code, or identity document.'
                  )}
                </p>
                <div className='bg-muted/50 grid gap-2 rounded-md p-3'>
                  <p className='text-sm'>{props.capabilities.notice}</p>
                  <label className='flex items-start gap-2'>
                    <input
                      type='checkbox'
                      className='mt-1'
                      checked={consent}
                      disabled={command.blocked}
                      onChange={(event) => {
                        setConsent(event.target.checked)
                        invalidateProfile()
                      }}
                      required
                    />
                    <span>
                      {t(
                        'I confirm the collection details are mine and consent to their use for this cashout.'
                      )}
                    </span>
                  </label>
                </div>
                <Button
                  type='submit'
                  className='justify-self-end'
                  disabled={
                    !form.success ||
                    !props.capabilities.notice ||
                    !props.capabilities.noticeVersion ||
                    command.blocked
                  }
                >
                  {command.busy
                    ? t('Validating collection details...')
                    : t('Review cashout application')}
                </Button>
              </form>
            )}
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}

export function CashoutUnavailable(props: {
  reason?: string
  retryAt?: string
}) {
  const { t } = useTranslation()
  return (
    <div className='text-muted-foreground space-y-1 text-sm' role='status'>
      <p>
        {t(
          cashoutReasonLabel(props.reason) ??
            'Cashout is not currently available.'
        )}
      </p>
      {props.retryAt && (
        <p>
          {t('Try again after {{time}}', {
            time: formatCashoutTime(props.retryAt),
          })}
        </p>
      )}
    </div>
  )
}

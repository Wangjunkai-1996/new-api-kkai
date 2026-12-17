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
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import {
  ShopErrorNotice,
  ShopLoading,
  ShopTime,
} from '@/features/shop/components/common'
import { useShopAction, useShopQuery } from '@/features/shop/hooks/use-shop'
import {
  notificationHistorySchema,
  type notificationSettingsSchema,
  notificationTestSchema,
} from '@/features/shop/schemas'

type NotificationSettings = z.infer<typeof notificationSettingsSchema>
export type NotificationDraft = Omit<
  NotificationSettings,
  'email_configured' | 'pushplus_configured'
> & {
  pushplus_token?: string
  clear_pushplus_token?: boolean
}

export function OrderNotifications(props: {
  saved: NotificationSettings
  version: string
  draft: NotificationDraft
  onChange: (draft: NotificationDraft) => void
  saving: boolean
  error?: 'email' | 'token' | 'events'
}) {
  const { t } = useTranslation()
  const test = useShopAction()
  const [expanded, setExpanded] = useState(false)
  const { saved, draft } = props
  const canTest =
    props.version !== '0' &&
    ((saved.email_enabled && saved.email_configured) ||
      (saved.pushplus_enabled && saved.pushplus_configured))
  const changed =
    Boolean(draft.pushplus_token || draft.clear_pushplus_token) ||
    draft.email !== saved.email ||
    draft.email_enabled !== saved.email_enabled ||
    draft.pushplus_enabled !== saved.pushplus_enabled ||
    draft.manual_paid !== saved.manual_paid ||
    draft.buyer_input_completed !== saved.buyer_input_completed ||
    draft.aftersale_created !== saved.aftersale_created
  const events = {
    manual_paid: t('Payment received for a manual delivery order'),
    buyer_input_completed: t(
      'Buyer details completed for a paid manual delivery order'
    ),
    aftersale_created: t('New after-sales request for any order'),
    test: t('Test notification'),
  }
  return (
    <section className='shop-panel xl:col-span-2'>
      <h2>{t('Order notifications')}</h2>
      <div className='grid gap-6 lg:grid-cols-2'>
        <div className='space-y-5'>
          <Field>
            <Field orientation='horizontal'>
              <FieldLabel htmlFor='shop-email-enabled'>
                {t('Email notifications')}
              </FieldLabel>
              <Switch
                id='shop-email-enabled'
                checked={draft.email_enabled}
                disabled={
                  props.saving ||
                  (!saved.email_configured && !saved.email_enabled)
                }
                onCheckedChange={(checked) =>
                  props.onChange({ ...draft, email_enabled: checked })
                }
              />
            </Field>
            {!saved.email_configured && (
              <FieldDescription>
                {t('Configure SMTP or Resend to send email notifications.')}
              </FieldDescription>
            )}
            <Input
              inputMode='email'
              aria-invalid={props.error === 'email'}
              aria-errormessage='shop-email-error'
              aria-label={t('Email address')}
              autoComplete='off'
              placeholder={t('Email address')}
              value={draft.email}
              disabled={props.saving || !saved.email_configured}
              onChange={(event) =>
                props.onChange({ ...draft, email: event.target.value })
              }
            />
            {props.error === 'email' && (
              <FieldError id='shop-email-error'>
                {t('Please enter a valid email address')}
              </FieldError>
            )}
          </Field>
          <Field>
            <Field orientation='horizontal'>
              <FieldLabel htmlFor='shop-pushplus-enabled'>
                {t('WeChat (PushPlus)')}
              </FieldLabel>
              <Switch
                id='shop-pushplus-enabled'
                checked={draft.pushplus_enabled}
                disabled={props.saving || draft.clear_pushplus_token}
                onCheckedChange={(checked) =>
                  props.onChange({ ...draft, pushplus_enabled: checked })
                }
              />
            </Field>
            <Input
              type='password'
              aria-invalid={props.error === 'token'}
              aria-errormessage='shop-token-error'
              aria-label={t('PushPlus token')}
              aria-describedby={
                draft.clear_pushplus_token ? undefined : 'shop-pushplus-help'
              }
              autoComplete='new-password'
              placeholder={t('PushPlus token')}
              value={draft.pushplus_token ?? ''}
              disabled={props.saving || draft.clear_pushplus_token}
              onChange={(event) =>
                props.onChange({
                  ...draft,
                  pushplus_token: event.target.value || undefined,
                })
              }
            />
            {props.error === 'token' && (
              <FieldError id='shop-token-error'>
                {t(
                  'Enter a PushPlus token with 16–128 letters, digits, hyphens or underscores.'
                )}
              </FieldError>
            )}
            {!draft.clear_pushplus_token && (
              <FieldDescription id='shop-pushplus-help'>
                {saved.pushplus_configured
                  ? t('A token is saved. Leave this field blank to keep it.')
                  : t(
                      'Follow the PushPlus official account on WeChat and verify your identity. Copy a message token, which has fewer permissions than a user token.'
                    )}
              </FieldDescription>
            )}
            {saved.pushplus_configured && !draft.pushplus_enabled && (
              <Field orientation='horizontal'>
                <Checkbox
                  id='shop-clear-pushplus'
                  disabled={props.saving}
                  checked={Boolean(draft.clear_pushplus_token)}
                  onCheckedChange={(checked) =>
                    props.onChange({
                      ...draft,
                      clear_pushplus_token: checked || undefined,
                      pushplus_token: undefined,
                    })
                  }
                />
                <FieldLabel htmlFor='shop-clear-pushplus'>
                  {t('Remove saved PushPlus token')}
                </FieldLabel>
              </Field>
            )}
          </Field>
        </div>
        <FieldSet>
          <FieldLegend>{t('Notifications to receive')}</FieldLegend>
          {(
            [
              'manual_paid',
              'buyer_input_completed',
              'aftersale_created',
            ] as const
          ).map((key) => (
            <Field key={key} orientation='horizontal'>
              <Checkbox
                id={`shop-notify-${key}`}
                disabled={props.saving}
                checked={draft[key]}
                onCheckedChange={(checked) =>
                  props.onChange({ ...draft, [key]: checked })
                }
              />
              <FieldLabel htmlFor={`shop-notify-${key}`}>
                {events[key]}
              </FieldLabel>
            </Field>
          ))}
          {props.error === 'events' && (
            <FieldError>
              {t('Select at least one event to receive notifications.')}
            </FieldError>
          )}
        </FieldSet>
      </div>
      <div className='shop-actions'>
        <Button
          type='button'
          variant='outline'
          className='h-auto max-w-full whitespace-normal'
          disabled={!canTest || changed || props.saving || test.pending}
          onClick={async () => {
            const result = await test.run(
              '/api/admin/shop/notifications/test',
              notificationTestSchema,
              { expected_version: props.version }
            )
            if (result?.queued) toast.success(t('Test notification queued.'))
          }}
        >
          {test.pending ? t('Processing') : t('Send test notification')}
        </Button>
        <FieldDescription>
          {t('Tests use all enabled channels. Save changes before testing.')}
        </FieldDescription>
      </div>
      <ShopErrorNotice error={test.error} />
      <details
        className='border-t pt-4'
        onToggle={(event) => setExpanded(event.currentTarget.open)}
      >
        <summary className='cursor-pointer text-sm font-medium'>
          {t('Last 10 notifications')}
        </summary>
        {expanded && <NotificationHistory events={events} />}
      </details>
    </section>
  )
}

function NotificationHistory(props: { events: Record<string, string> }) {
  const { t } = useTranslation()
  const history = useShopQuery(
    '/api/admin/shop/notifications',
    notificationHistorySchema
  )
  const statuses = {
    pending: t('Queued'),
    submitted: t('Accepted by provider'),
    failed: t('Failed'),
    retrying: t('Retrying'),
    skipped: t('Skipped'),
  }
  return (
    <div className='mt-3 space-y-3'>
      <Button
        type='button'
        variant='outline'
        disabled={history.isFetching}
        onClick={() => void history.refetch()}
      >
        {t('Refresh')}
      </Button>
      <ShopErrorNotice error={history.error} />
      {history.isPending && <ShopLoading />}
      {history.data?.items.length === 0 && (
        <FieldDescription>{t('No notifications yet.')}</FieldDescription>
      )}
      <ul className='divide-y'>
        {history.data?.items.map((item) => (
          <li
            key={item.id}
            className='flex flex-wrap items-baseline justify-between gap-2 py-3 text-sm'
          >
            <div className='space-y-1'>
              <p>{props.events[item.kind]}</p>
              <div className='shop-muted flex flex-wrap gap-x-3'>
                {item.order_no && (
                  <Link
                    to='/shop-admin/orders/$orderNo'
                    params={{ orderNo: item.order_no }}
                    className='break-all underline'
                  >
                    {item.order_no}
                  </Link>
                )}
                <ShopTime value={item.created_at} />
              </div>
            </div>
            <span
              className={
                item.status === 'failed' ? 'text-destructive' : undefined
              }
            >
              {item.channel === 'email' ? t('Email') : t('WeChat (PushPlus)')} ·{' '}
              {statuses[item.status]}
            </span>
          </li>
        ))}
      </ul>
    </div>
  )
}

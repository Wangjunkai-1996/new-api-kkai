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
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { beijing } from '@/features/quality/format'

import {
  useQualityWrite,
  type QualityAction,
  type WriteBody,
} from './quality-admin'

const fields = z.object({
  reason: z.string().trim().min(1).max(128),
  day: z.iso.date(),
  settlement_time: z.string().regex(/^([01]\d|2[0-3]):[0-5]\d$/),
  paused: z.boolean(),
  promotion_enabled: z.boolean(),
  action: z.enum(['', 'recheck', 'confirm_eligible', 'confirm_excluded']),
  evidence: z.string().trim().max(180),
})

function operation(target: QualityAction) {
  const id = encodeURIComponent
  switch (target.kind) {
    case 'simulate':
      return {
        path: 'simulations',
        version: target.group.policy_version,
        label: target.group.group_key,
      }
    case 'enable':
    case 'disable':
      return {
        path: `groups/${id(target.group.group_uid)}`,
        version: target.group.policy_version,
        label: target.group.group_key,
      }
    case 'verify':
      return {
        path: `simulations/${id(target.simulation.id)}/verify`,
        version: target.simulation.version,
        label: target.simulation.id,
      }
    case 'retry':
      return {
        path: `batches/${id(target.batch.batch_id)}/retry`,
        version: target.batch.version,
        label: target.batch.batch_id,
      }
    case 'resolve':
      return {
        path: `reviews/${id(target.review.id)}/resolve`,
        version: target.review.version,
        label: target.review.id,
      }
    case 'settings':
      return {
        path: 'settings',
        version: target.settings.version,
        label: target.settings.settlement_time,
      }
  }
}

function writeBody(
  target: QualityAction,
  input: z.infer<typeof fields>
): WriteBody {
  const op = operation(target)
  const data: WriteBody['data'] = {
    reason: input.reason,
    expected_version: op.version,
  }
  if (
    (target.kind === 'simulate' && target.initialWindow) ||
    ((target.kind === 'verify' || target.kind === 'enable') &&
      target.simulation.window)
  ) {
    data.initial_window = true
  }
  switch (target.kind) {
    case 'simulate':
      Object.assign(data, { group_uid: target.group.group_uid, day: input.day })
      break
    case 'disable':
      data.action = 'disable'
      break
    case 'enable':
      Object.assign(data, {
        action: 'enable',
        simulation_id: target.simulation.id,
      })
      break
    case 'resolve':
      Object.assign(data, { action: input.action, evidence: input.evidence })
      break
    case 'settings':
      Object.assign(data, {
        paused: input.paused,
        settlement_time: input.settlement_time,
        promotion_enabled: input.promotion_enabled,
      })
      break
  }
  return {
    path: op.path,
    method: ['enable', 'disable', 'settings'].includes(target.kind)
      ? 'put'
      : 'post',
    data,
  }
}

export function QualityConfirm(props: {
  target: QualityAction
  close: () => void
}) {
  const { t } = useTranslation()
  const target = props.target
  const mutation = useQualityWrite(props.close)
  const op = operation(target)
  const [now] = useState(() => Date.now())
  const initialWindow = target.kind === 'simulate' && target.initialWindow
  const review = target.kind === 'resolve' ? target.review : undefined
  const recheck = Boolean(
    review?.charge_id || review?.reason === 'model_unresolved'
  )
  const yesterday = beijing(now - 86400000).slice(0, 10)
  const form = useForm<z.infer<typeof fields>>({
    resolver: zodResolver(fields),
    defaultValues: {
      reason: '',
      day: initialWindow ? beijing(now).slice(0, 10) : yesterday,
      paused: false,
      promotion_enabled: false,
      settlement_time: '01:00',
      action: recheck ? 'recheck' : '',
      evidence: '',
      ...(target.kind === 'settings' ? target.settings : {}),
    },
  })
  const titles = {
    simulate: initialWindow
      ? t('Test a settled interval')
      : t('Run simulation'),
    enable: t('Enable coverage'),
    disable: t('Disable coverage'),
    verify: t('Verify simulation'),
    settings: t('Daily quality settlement'),
    resolve: t('Review evidence'),
    retry: t('Retry batch'),
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) props.close()
      }}
    >
      <DialogContent className='max-h-[90dvh] overflow-y-auto'>
        <DialogHeader>
          <DialogTitle>{titles[target.kind]}</DialogTitle>
          <DialogDescription className='wrap-anywhere'>
            {op.label} · v{op.version}
          </DialogDescription>
        </DialogHeader>
        <form
          className='space-y-4 text-sm'
          onSubmit={(event) => {
            event.stopPropagation()
            void form.handleSubmit((values) => {
              if (
                target.kind === 'resolve' &&
                (!values.action ||
                  !values.evidence ||
                  new TextEncoder().encode(values.evidence).length > 191)
              ) {
                form.setError('evidence', { message: t('Required') })
                return
              }
              mutation.mutate(writeBody(target, values))
            })(event)
          }}
        >
          <fieldset disabled={mutation.isPending} className='grid gap-4'>
            {target.kind === 'simulate' && (
              <>
                <p>{t('Simulations do not issue refunds.')}</p>
                {initialWindow ? (
                  <p>
                    {t(
                      'The system selects a settled interval with continuous checks today. Earlier usage will not be refunded.'
                    )}
                  </p>
                ) : (
                  <label>
                    {t('Usage date')}
                    <Input
                      type='date'
                      max={beijing(now).slice(0, 10)}
                      required
                      {...form.register('day')}
                    />
                  </label>
                )}
              </>
            )}
            {(target.kind === 'verify' || target.kind === 'enable') &&
              target.simulation.window && (
                <p className='tabular-nums'>
                  {t('Trial interval (Beijing)')}
                  <br />
                  {beijing(target.simulation.window.start_ms)} →{' '}
                  {beijing(target.simulation.window.end_ms)}
                  <br />
                  {t(
                    'Coverage starts on activation. Earlier usage will not be refunded.'
                  )}
                </p>
              )}
            {target.kind === 'disable' && (
              <p>
                {t('Coverage continues until recovery for any open incident.')}
              </p>
            )}
            {target.kind === 'enable' && (
              <p className='wrap-anywhere'>
                {target.simulation.day} · {target.simulation.id}
                <br />
                {(target.group.covered_models ?? []).join(', ')}
              </p>
            )}
            {target.kind === 'settings' && (
              <>
                <label>
                  {t('Settlement time (Beijing)')}
                  <Input
                    type='time'
                    required
                    {...form.register('settlement_time')}
                  />
                </label>
                <label className='flex gap-2'>
                  <input type='checkbox' {...form.register('paused')} />
                  {t('Pause settlement without cancelling eligibility')}
                </label>
                <label className='flex gap-2'>
                  <input
                    type='checkbox'
                    {...form.register('promotion_enabled')}
                  />
                  {t('Show coverage on the homepage')}
                </label>
              </>
            )}
            {target.kind === 'resolve' && (
              <>
                <p className='wrap-anywhere'>
                  {target.review.reason} ·{' '}
                  {target.review.charge_id || target.review.group_uid}
                </p>
                <label>
                  {t('Decision')}
                  <select
                    className='bg-background mt-1 block h-9 w-full rounded-md border px-2'
                    {...form.register('action')}
                  >
                    {recheck && <option value='recheck'>{t('Recheck')}</option>}
                    {!recheck && target.review.end_at_ms > 0 && (
                      <>
                        <option disabled value=''>
                          —
                        </option>
                        <option value='confirm_eligible'>
                          {t('Confirm eligible')}
                        </option>
                        <option value='confirm_excluded'>
                          {t('Confirm excluded')}
                        </option>
                      </>
                    )}
                  </select>
                </label>
                {review?.request_id && (
                  <p className='wrap-anywhere'>
                    {t('Request ID')} · <bdi>{review.request_id}</bdi>
                  </p>
                )}
                {review?.charge_id && (
                  <p className='text-muted-foreground'>
                    {t(
                      'Recheck uses the original billing and dispatch records. Missing evidence keeps the charge under review.'
                    )}
                  </p>
                )}
                <label>
                  {t('Evidence reference')}
                  <Input
                    required
                    maxLength={180}
                    {...form.register('evidence')}
                  />
                </label>
              </>
            )}
            <label>
              {t('Reason')}
              <Input required maxLength={128} {...form.register('reason')} />
            </label>
            {Object.keys(form.formState.errors).length > 0 && (
              <p role='alert'>{t('Check the required fields.')}</p>
            )}
          </fieldset>
          {mutation.isError && (
            <p role='alert'>
              {t(
                'Check the result before retrying. An identical retry uses the same request ID.'
              )}
            </p>
          )}
          <DialogFooter>
            <Button
              type='button'
              variant='outline'
              disabled={mutation.isPending}
              onClick={props.close}
            >
              {t('Cancel')}
            </Button>
            <Button type='submit' disabled={mutation.isPending}>
              {mutation.isPending ? t('Saving...') : t('Confirm')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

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
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getGroupCandyCatalog } from '../api'
import { useUpdateOption } from '../hooks/use-update-option'
import { safeJsonParse } from '../utils/json-parser'
import { useQualityGroups, type AdminGroup } from './quality-admin'
import { QualityGroupControls } from './quality-groups'

const schema = z.object({ models: z.array(z.string()) })
const savedModels = z.record(z.string(), z.string()).catch({})

export function GroupCandySettings(props: { models: string }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const quality = useQualityGroups(open && !!props.models)
  const query = useQuery({
    queryKey: ['system-options', 'group-candy-models'],
    queryFn: async () =>
      requireServerSuccess(await getGroupCandyCatalog()).data,
    enabled: open && !!props.models,
  })

  // Older servers omit this option. An empty selection is sent as '{}'.
  if (!props.models) return null
  const saved = savedModels.parse(safeJsonParse(props.models))

  return (
    <details
      className='border-b pb-3 text-sm'
      onToggle={(event) => setOpen(event.currentTarget.open)}
    >
      <summary className='cursor-pointer font-medium'>
        {t('GPT reasoning checks')}
        <span className='text-muted-foreground ml-2 font-normal'>
          {Object.keys(saved).length || t('Off')}
        </span>
      </summary>
      <p className='text-muted-foreground my-3'>
        {t(
          'Select a GPT model to run the candy test every 5 minutes. Each enabled group makes up to 288 billable requests daily. Results appear in Group Status.'
        )}
      </p>
      {query.isLoading && t('Loading...')}
      {query.isError && (
        <p role='alert'>
          {t('Failed to load models')}{' '}
          <Button variant='link' size='sm' onClick={() => void query.refetch()}>
            {t('Retry')}
          </Button>
        </p>
      )}
      {query.data && (
        <CandyForm
          key={JSON.stringify([props.models, Object.keys(query.data).sort()])}
          saved={saved}
          catalog={query.data}
          quality={quality.isError ? undefined : quality.data?.items}
        />
      )}
    </details>
  )
}

function CandyForm(props: {
  saved: Record<string, string>
  catalog: Record<string, string[]>
  quality?: AdminGroup[] | null
}) {
  const { t } = useTranslation()
  const update = useUpdateOption()
  const groups = [
    ...new Set([...Object.keys(props.saved), ...Object.keys(props.catalog)]),
  ].sort()
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: { models: groups.map((group) => props.saved[group] ?? '') },
  })
  if (!groups.length) return <p>{t('No models available')}</p>

  return (
    <form
      onSubmit={form.handleSubmit((values) => {
        const targets = groups
          .map((group, i) => [group, values.models[i]])
          .filter(([, name]) => name)
        update.mutate({
          key: 'GroupCandyModels',
          value: JSON.stringify(Object.fromEntries(targets)),
        })
      })}
    >
      <fieldset disabled={update.isPending} className='divide-y'>
        {groups.map((group, i) => {
          const names = props.catalog[group] ?? []
          const current = props.saved[group]
          const policy = props.quality?.find((row) => row.group_key === group)
          return (
            <div
              key={group}
              className={
                policy ? 'grid items-center gap-3 py-3 lg:grid-cols-2' : ''
              }
            >
              <label className='flex flex-wrap items-center justify-between gap-2 py-2'>
                <span className='wrap-anywhere'>{group}</span>
                <select
                  className='border-input bg-background focus-visible:ring-ring disabled:bg-muted disabled:text-muted-foreground h-9 w-64 max-w-full rounded-md border px-2 focus-visible:ring-2 disabled:cursor-not-allowed'
                  {...form.register(`models.${i}`)}
                  disabled={!!policy && policy.mode !== 'off'}
                >
                  <option value=''>{t('Off')}</option>
                  {current && !names.includes(current) && (
                    <option value={current} disabled>
                      {current} · {t('Unavailable')}
                    </option>
                  )}
                  {names.map((name) => (
                    <option key={name} value={name}>
                      {name}
                    </option>
                  ))}
                </select>
              </label>
              {policy && (
                <QualityGroupControls key={policy.group_uid} group={policy} />
              )}
            </div>
          )
        })}
      </fieldset>
      <Button
        type='submit'
        size='sm'
        disabled={!form.formState.isDirty || update.isPending}
        className='mt-2'
      >
        {update.isPending ? t('Saving...') : t('Save checks')}
      </Button>
    </form>
  )
}

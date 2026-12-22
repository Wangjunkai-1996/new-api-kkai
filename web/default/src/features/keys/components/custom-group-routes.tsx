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
import { ArrowRight, ChevronDown, Info, Route } from 'lucide-react'
import { useMemo, useState, type ComponentProps } from 'react'
import { useTranslation } from 'react-i18next'

import { AutoGroupOrderItem } from '@/components/auto-group-order-item'
import { cn } from '@/lib/utils'

import { resolveApiKeyGroupFamily } from '../lib/api-key-group-family'
import { groupRoutes } from '../lib/group-routes'
import type { ApiKeyGroupOption } from './api-key-group-combobox'
import { ApiKeyGroupSignal } from './api-key-group-signal'
import { ApiKeyGroupBrand } from './api-key-group-trigger'

type OrderItemProps = Pick<
  ComponentProps<typeof AutoGroupOrderItem>,
  'group' | 'index' | 'count' | 'onMove' | 'onRemove'
> & {
  studio?: boolean
  retry?: boolean
  option?: ApiKeyGroupOption
}

function Ratio({ value }: { value: ApiKeyGroupOption['ratio'] }) {
  if (value == null || value === '' || !Number.isFinite(Number(value))) {
    return null
  }
  return (
    <span className='shrink-0 text-[13px] font-semibold tabular-nums'>
      {value}×
    </span>
  )
}

export function CustomGroupOrderItem({
  option,
  studio,
  retry,
  ...item
}: OrderItemProps) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState(false)
  const models = option?.models ?? []
  const label = option?.label ?? item.group
  return (
    <AutoGroupOrderItem
      {...item}
      displayName={label}
      leading={
        <span
          aria-hidden
          className='text-muted-foreground hidden text-center text-xs tabular-nums min-[541px]:block'
        >
          #{item.index + 1}
        </span>
      }
      content={
        <>
          <button
            type='button'
            disabled={!models.length}
            aria-expanded={expanded}
            onClick={() => setExpanded(!expanded)}
            className='row-span-2 flex min-w-0 items-center gap-2 text-start min-[541px]:row-span-1'
          >
            <span className='bg-muted grid size-7 shrink-0 place-items-center rounded-[9px] min-[541px]:size-8'>
              <ApiKeyGroupBrand
                family={option && resolveApiKeyGroupFamily(option)}
                size={19}
              />
            </span>
            <span className='min-w-0 [overflow-wrap:anywhere]'>
              <span className='block text-sm font-medium'>{label}</span>
              {studio && (
                <ApiKeyGroupSignal group={item.group} variant='trigger' />
              )}
              {!studio && label !== item.group && (
                <span className='text-muted-foreground block text-xs'>
                  {item.group}
                </span>
              )}
              {option ? (
                <span className='text-muted-foreground flex items-center gap-1 text-xs'>
                  {t('{{count}} models', { count: models.length })}
                  <ChevronDown
                    aria-hidden
                    className={cn('size-3', expanded && 'rotate-180')}
                  />
                </span>
              ) : (
                <span className='text-destructive text-xs'>
                  {t('Unavailable')}
                </span>
              )}
            </span>
          </button>
          {option && (
            <span className='bg-muted justify-self-end rounded-md px-2 py-0.5 leading-tight'>
              <Ratio value={option.ratio} />
            </span>
          )}
        </>
      }
      details={
        <>
          {studio && item.index < item.count - 1 && (
            <span className='keys-link'>
              {retry
                ? t('Unsupported model or failure → next group')
                : t('Only unsupported models go to the next group')}
            </span>
          )}
          {expanded && models.length > 0 && (
            <div className='col-span-full flex min-w-0 flex-wrap gap-1.5 ps-8 pb-2 min-[541px]:ps-14'>
              {models.map((model) => (
                <span
                  key={model}
                  className='bg-muted rounded-md px-2 py-1 text-xs [overflow-wrap:anywhere]'
                >
                  {model}
                </span>
              ))}
            </div>
          )}
        </>
      }
    />
  )
}

type RouteProps = {
  groups: string[]
  options: ApiKeyGroupOption[]
  retry: boolean
  modelLimits: string[]
  modelMatchNames?: Record<string, string[]>
  studio?: boolean
}

export function CustomGroupRoutes(props: RouteProps) {
  const { t } = useTranslation()
  const [all, setAll] = useState(false)
  const { groups, options, modelLimits, retry, modelMatchNames } = props
  const [query, setQuery] = useState('')
  const [simulate, setSimulate] = useState(false)
  const routes = useMemo(
    () => groupRoutes(groups, options, modelLimits, modelMatchNames),
    [groups, options, modelLimits, modelMatchNames]
  )
  const shared = routes.filter(([, members]) => members.length > 1)
  const failed = props.studio && simulate && retry && groups.length > 1
  const failedGroup = failed
    ? options.find((option) => option.value === groups[0])
    : undefined
  const defaults = failed || all || !shared.length ? routes : shared
  const visible = query
    ? routes.filter(([model]) =>
        model.toLowerCase().includes(query.toLowerCase())
      )
    : defaults
  if (!groups.length) return null
  if (!routes.length) {
    return (
      <p role='status' className='text-muted-foreground text-sm'>
        {t('No models match the selected groups and model limits.')}
      </p>
    )
  }
  return (
    <div className='space-y-2'>
      {props.studio && (
        <div className='keys-coverage'>
          <strong>
            {t('{{total}} models · {{backups}} with backups', {
              total: routes.length,
              backups: shared.length,
            })}
          </strong>
          {retry && groups.length > 1 && (
            <button
              type='button'
              aria-pressed={!!failed}
              onClick={() => setSimulate(!simulate)}
            >
              {failed ? t('End test') : t('Test group #1 failure')}
            </button>
          )}
          {failed && (
            <p className='keys-simulation' role='status'>
              {t(
                'Simulating an outage of #1 {{group}}. Live routing is unchanged.',
                { group: failedGroup?.label ?? groups[0] }
              )}
            </p>
          )}
          <input
            type='search'
            value={query}
            aria-label={t('Search models')}
            placeholder={t('Search models')}
            onChange={(e) => setQuery(e.target.value)}
          />
          {!visible.length && <span>{t('No models found')}</span>}
        </div>
      )}
      <section className='bg-primary/10 rounded-[12px] p-3.5'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h3 className='flex items-center gap-2 text-sm font-medium'>
            <Route aria-hidden className='size-4' />
            {!failed && shared.length && !all
              ? t('Shared model routes')
              : t('Model route preview')}
          </h3>
          {!failed && shared.length > 0 && shared.length < routes.length && (
            <button
              type='button'
              className='flex items-center gap-1 text-[13px] text-blue-700 dark:text-blue-300'
              aria-expanded={all}
              onClick={() => setAll(!all)}
            >
              {all
                ? t('Show shared models only')
                : t('View all {{count}} models', { count: routes.length })}
              <ChevronDown
                aria-hidden
                className={cn('size-4', all && 'rotate-180')}
              />
            </button>
          )}
        </div>
        <div className='mt-2 max-h-72 divide-y overflow-y-auto'>
          {visible.map(([model, members]) => {
            const affected = failed && members[0].value === groups[0]
            const available = retry
              ? members.slice(affected ? 1 : 0)
              : members.slice(0, 1)
            return (
              <div
                key={model}
                className='grid items-center gap-2 py-2 text-[13px] [overflow-wrap:anywhere] min-[541px]:grid-cols-[120px_minmax(0,1fr)]'
              >
                <strong className='font-medium'>{model}</strong>
                <ol className='flex min-w-0 flex-wrap gap-1.5'>
                  {!available.length && (
                    <li className='text-destructive'>{t('No backup')}</li>
                  )}
                  {available.map((option, i) => (
                    <li
                      key={option.value}
                      className='flex min-w-0 items-center gap-1.5'
                    >
                      {i > 0 && (
                        <ArrowRight
                          aria-hidden
                          className='size-4 shrink-0 text-blue-700 dark:text-blue-300'
                        />
                      )}
                      <span
                        className='bg-background border-primary/30 flex min-w-0 items-center gap-1.5 rounded-[7px] border px-2 py-1'
                        title={option.value}
                        data-takeover={affected && i === 0}
                      >
                        {affected && i === 0 && (
                          <strong>
                            {t('Switched to #{{position}}', {
                              position: groups.indexOf(option.value) + 1,
                            })}
                          </strong>
                        )}
                        <span>{option.label}</span>
                        <span className='text-blue-700 dark:text-blue-300'>
                          <Ratio value={option.ratio} />
                        </span>
                      </span>
                    </li>
                  ))}
                </ol>
              </div>
            )
          })}
        </div>
      </section>
      {retry && groups.length > 1 && (
        <p className='text-muted-foreground text-xs'>
          <Info aria-hidden className='me-1 inline size-3.5' />
          {t(
            'Requests with a locked price or session can only retry within the original group.'
          )}
        </p>
      )}
    </div>
  )
}

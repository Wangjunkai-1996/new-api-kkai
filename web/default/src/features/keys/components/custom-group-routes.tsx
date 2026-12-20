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
import type { ApiKeyGroupOption } from './api-key-group-combobox'
import { ApiKeyGroupBrand } from './api-key-group-trigger'

type OrderItemProps = Pick<
  ComponentProps<typeof AutoGroupOrderItem>,
  'group' | 'index' | 'count' | 'onMove' | 'onRemove'
> & {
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

export function CustomGroupOrderItem({ option, ...item }: OrderItemProps) {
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
          {item.index + 1}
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
              {label !== item.group && (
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
        expanded &&
        models.length > 0 && (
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
        )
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
}

export function CustomGroupRoutes(props: RouteProps) {
  const { t } = useTranslation()
  const [all, setAll] = useState(false)
  const { groups, options, modelLimits, retry, modelMatchNames } = props
  const routes = useMemo(() => {
    const allowed = new Set(modelLimits)
    const byGroup = new Map(options.map((option) => [option.value, option]))
    const byModel = new Map<string, ApiKeyGroupOption[]>()
    for (const group of groups) {
      const option = byGroup.get(group)
      if (!option) continue
      for (const model of new Set(option.models)) {
        if (allowed.size && !allowed.has(model)) {
          const aliases =
            modelMatchNames && Object.hasOwn(modelMatchNames, model)
              ? modelMatchNames[model]
              : undefined
          if (
            !Array.isArray(aliases) ||
            !aliases.some((name) => allowed.has(name))
          ) {
            continue
          }
        }
        const members = byModel.get(model) ?? []
        members.push(option)
        byModel.set(model, members)
      }
    }
    return [...byModel]
  }, [groups, options, modelLimits, modelMatchNames])
  const shared = routes.filter(([, members]) => members.length > 1)
  const visible = all || !shared.length ? routes : shared
  if (!groups.length) return null
  if (!visible.length) {
    return (
      <p role='status' className='text-muted-foreground text-sm'>
        {t('No models match the selected groups and model limits.')}
      </p>
    )
  }
  return (
    <div className='space-y-2'>
      <section className='bg-primary/10 rounded-[12px] p-3.5'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h3 className='flex items-center gap-2 text-sm font-medium'>
            <Route aria-hidden className='size-4' />
            {shared.length && !all
              ? t('Shared model routes')
              : t('Model route preview')}
          </h3>
          {shared.length > 0 && shared.length < routes.length && (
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
          {visible.map(([model, members]) => (
            <div
              key={model}
              className='grid items-center gap-2 py-2 text-[13px] [overflow-wrap:anywhere] min-[541px]:grid-cols-[120px_minmax(0,1fr)]'
            >
              <strong className='font-medium'>{model}</strong>
              <ol className='flex min-w-0 flex-wrap gap-1.5'>
                {(retry ? members : members.slice(0, 1)).map((option, i) => (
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
                    >
                      <span>{option.label}</span>
                      <span className='text-blue-700 dark:text-blue-300'>
                        <Ratio value={option.ratio} />
                      </span>
                    </span>
                  </li>
                ))}
              </ol>
            </div>
          ))}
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

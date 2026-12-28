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
import { Clock3, Layers2, ListFilter, RefreshCw, Search, X } from 'lucide-react'
import { useEffect, type RefObject } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'

import { GROUP_STATUS_META } from '../status'
import type {
  GroupStatusCounts,
  GroupStatusFilter,
  GroupStatusResult,
  GroupStatusWindow,
} from '../types'
import { GroupStatusSummary } from './group-status-summary'

import './header.css'

type ToolbarProps = {
  result?: GroupStatusResult
  isError: boolean
  window: GroupStatusWindow
  onWindowChange: (value: GroupStatusWindow) => void
  isFetching: boolean
  onRefresh: () => void
  counts: GroupStatusCounts
  matched: number
  covered?: boolean
  eligible?: number
  onCoveredChange?: (active: boolean) => void
  showCoverage?: boolean
  showFilters: boolean
  query: string
  onQueryChange: (value: string) => void
  status: GroupStatusFilter
  onStatusChange: (value: GroupStatusFilter) => void
  family: string
  families: string[]
  onFamilyChange: (value: string) => void
  onReset: () => void
  searchRef: RefObject<HTMLInputElement | null>
}

const WINDOWS = ['now', '15m', '1h', '6h', '24h'] as const
const STATUSES = [
  'excellent',
  'smooth',
  'stable',
  'unstable',
  'unavailable',
  'unknown',
] as const

export function GroupStatusToolbar({ searchRef, ...props }: ToolbarProps) {
  const { t } = useTranslation()
  useEffect(() => {
    function focusSearch(event: KeyboardEvent) {
      if (
        event.key !== '/' ||
        event.defaultPrevented ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey ||
        event.isComposing
      ) {
        return
      }
      if (
        event.target instanceof HTMLElement &&
        (event.target.isContentEditable ||
          event.target.closest(
            'input,textarea,select,[role="dialog"],[role="combobox"]'
          ))
      ) {
        return
      }
      if (searchRef.current) {
        event.preventDefault()
        searchRef.current.focus()
      }
    }
    document.addEventListener('keydown', focusSearch)
    return () => document.removeEventListener('keydown', focusSearch)
  }, [searchRef])

  const buckets = [
    ['all', t('Visible groups')],
    ['healthy', t('Operating normally')],
    ['attention', t('Needs attention')],
    ['unknown', t('No requests yet')],
  ] as const
  const searchLabel = t('Search group names, IDs or descriptions')
  const filtered =
    props.covered ||
    props.query.trim() !== '' ||
    props.status !== 'all' ||
    props.family !== 'all'

  return (
    <>
      <div className='gs-directory-heading'>
        <div className='gs-directory-title'>
          <h1>
            {t('My groups')} {props.showFilters && <span>{props.matched}</span>}
          </h1>
          <GroupStatusSummary result={props.result} isError={props.isError} />
        </div>
        <div className='gs-window-actions'>
          <div
            className='gs-window-buttons'
            role='group'
            aria-label={t('Status window')}
          >
            {WINDOWS.map((value) => (
              <Button
                key={value}
                variant='ghost'
                size='sm'
                aria-pressed={value === props.window}
                onClick={() => props.onWindowChange(value)}
              >
                {value === 'now' ? t('Now') : t(value)}
              </Button>
            ))}
          </div>
          <div className='gs-window-select gs-select'>
            <Clock3 aria-hidden='true' />
            <NativeSelect
              value={props.window}
              aria-label={t('Status window')}
              onChange={(event) =>
                props.onWindowChange(event.target.value as GroupStatusWindow)
              }
            >
              {WINDOWS.map((value) => (
                <option key={value} value={value}>
                  {value === 'now' ? t('Live · last 5 minutes') : t(value)}
                </option>
              ))}
            </NativeSelect>
          </div>
          <Button
            variant='outline'
            size='icon'
            className='gs-refresh'
            disabled={props.isFetching}
            aria-busy={props.isFetching}
            aria-label={t('Refresh')}
            title={t('Refresh')}
            onClick={props.onRefresh}
          >
            <RefreshCw
              className={
                props.isFetching ? 'motion-safe:animate-spin' : undefined
              }
              aria-hidden='true'
            />
          </Button>
        </div>
      </div>
      {props.showFilters && (
        <>
          <div
            className='gs-quick-filters'
            role='group'
            aria-label={t('Filter by status')}
          >
            {buckets.map(([value, label]) => (
              <Button
                key={value}
                variant='ghost'
                size='sm'
                aria-pressed={value === props.status}
                onClick={() => props.onStatusChange(value)}
              >
                {value !== 'all' && <i aria-hidden='true' data-tone={value} />}
                {label} <b>{props.counts[value]}</b>
              </Button>
            ))}
            {props.showCoverage && (
              <Button
                variant='ghost'
                size='sm'
                aria-pressed={props.covered}
                onClick={() => props.onCoveredChange?.(!props.covered)}
              >
                {t('GPT protection')} <b>{props.eligible}</b>
              </Button>
            )}
          </div>
          <div className='gs-search-filters'>
            <div className='gs-search-field'>
              <Search aria-hidden='true' />
              <Input
                type='text'
                ref={searchRef}
                value={props.query}
                autoComplete='off'
                aria-label={searchLabel}
                placeholder={searchLabel}
                aria-keyshortcuts='/'
                onChange={(event) => props.onQueryChange(event.target.value)}
                onKeyDown={(event) => {
                  if (
                    event.key === 'Escape' &&
                    !event.nativeEvent.isComposing
                  ) {
                    event.preventDefault()
                    props.onQueryChange('')
                  }
                }}
              />
              {props.query ? (
                <Button
                  variant='ghost'
                  size='icon-xs'
                  className='gs-clear-query'
                  aria-label={t('Clear search')}
                  onClick={() => {
                    props.onQueryChange('')
                    searchRef.current?.focus()
                  }}
                >
                  <X aria-hidden='true' />
                </Button>
              ) : (
                <kbd aria-hidden='true'>/</kbd>
              )}
            </div>
            <div className='gs-select' data-active={props.status !== 'all'}>
              <ListFilter aria-hidden='true' />
              <NativeSelect
                aria-label={t('Filter by status')}
                value={props.status}
                onChange={(event) =>
                  props.onStatusChange(event.target.value as GroupStatusFilter)
                }
              >
                <option value='all'>{t('All statuses')}</option>
                <optgroup label={t('Status summary')}>
                  <option value='healthy'>{t('Operating normally')}</option>
                  <option value='attention'>{t('Needs attention')}</option>
                </optgroup>
                <optgroup label={t('Detailed status')}>
                  {STATUSES.map((status) => (
                    <option key={status} value={status}>
                      {status === 'unknown'
                        ? t('No requests yet')
                        : t(GROUP_STATUS_META[status].labelKey)}
                    </option>
                  ))}
                </optgroup>
              </NativeSelect>
            </div>
            <div className='gs-select' data-active={props.family !== 'all'}>
              <Layers2 aria-hidden='true' />
              <NativeSelect
                aria-label={t('Filter by model family')}
                value={props.family}
                onChange={(event) => props.onFamilyChange(event.target.value)}
              >
                <option value='all'>{t('All model families')}</option>
                {props.family !== 'all' &&
                  !props.families.includes(props.family) && (
                    <option value={props.family} disabled>
                      {t(props.family)}
                    </option>
                  )}
                {props.families.map((family) => (
                  <option key={family} value={family}>
                    {t(family)}
                  </option>
                ))}
              </NativeSelect>
            </div>
          </div>
          {filtered && (
            <div className='gs-matched'>
              <span role='status'>
                {t('Matched {{matched}} of {{total}} groups', {
                  matched: props.matched,
                  total: props.counts.all,
                })}
              </span>
              <Button
                variant='link'
                size='sm'
                onClick={() => {
                  props.onReset()
                  searchRef.current?.focus()
                }}
              >
                {t('Reset filters')}
              </Button>
            </div>
          )}
        </>
      )}
    </>
  )
}

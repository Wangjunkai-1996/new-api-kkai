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
import { Dialog } from '@base-ui/react/dialog'
import {
  ArrowLeft,
  Check,
  ChevronDown,
  ChevronRight,
  Info,
  Layers,
  ListChecks,
  Search,
  X,
} from 'lucide-react'
import { Reorder } from 'motion/react'
import {
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'

import {
  resolveApiKeyGroupFamily,
  normalizeApiKeyGroupSearch,
  type ApiKeyGroupFamily,
} from '../lib/api-key-group-family'
import type { ApiKeyGroupOption } from './api-key-group-combobox'
import { ApiKeyGroupSignal, useGroupRates } from './api-key-group-signal'
import { ApiKeyGroupBrand, ApiKeyGroupRatio } from './api-key-group-trigger'
import { CustomGroupOrderItem, CustomGroupRoutes } from './custom-group-routes'

type Entry = {
  option: ApiKeyGroupOption
  family: ApiKeyGroupFamily
  label: string
  search: string
}

export type GroupOrderDraft = {
  retry: boolean
  modelLimits: string[]
  modelMatchNames?: Record<string, string[]>
  onSingle: () => void
  saving?: boolean
  refreshing?: boolean
  immediate?: boolean
}
type MenuProps = {
  options: ApiKeyGroupOption[]
  keyName?: string
  statusContent?: ReactNode
  selected?: string
  onSelect?: (id: string) => void
  onEdit?: () => void
  customCount?: number
  members?: {
    selected: string[]
    maxCount: number
    draft?: GroupOrderDraft
    onConfirm: (ids: string[], retry: boolean) => void
  }
}

function familyRank(family: ApiKeyGroupFamily) {
  if (family.kind === 'auto') return 0
  if (family.name === 'OpenAI') return 1
  if (family.name === 'Claude') return 2
  if (family.kind === 'provider') return 3
  if (family.kind === 'mixed') return 4
  return 5
}

type Filter = { query: string; family: string | null; only: boolean }
const initial: Filter = { query: '', family: null, only: false }

export function ApiKeyGroupFamilyMenu(props: MenuProps) {
  const { t } = useTranslation()
  const { members } = props
  const listId = useId()
  const list = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const rail = useRef<HTMLDivElement>(null)
  const [expanded, setExpanded] = useState(false)
  const [details, setDetails] = useState(false)
  const [pending, setPending] = useState(() => members?.selected ?? [])
  const [retry, setRetry] = useState(members?.draft?.retry ?? true)
  const [sort, setSort] = useState<'rate' | 'ratio'>()
  const rates = useGroupRates()
  const [cursor, setCursor] = useState<string>()
  // Undefined follows a saved group until the user explicitly browses.
  const [filter, setFilter] = useState<Filter>()
  const positions = useRef(new Map<string, number>())
  const previousSearch = useRef({ all: initial, selected: initial })
  const previousList = useRef(initial)
  const full = !!members && pending.length >= members.maxCount

  const entries = useMemo(() => {
    const labels = {
      auto: t('Automatic routing'),
      mixed: t('Multiple providers'),
      other: t('Other groups'),
    }
    return props.options
      .map((option) => {
        const family = resolveApiKeyGroupFamily(option)
        const label =
          family.kind === 'provider' ? family.name : labels[family.kind]
        const ratio =
          typeof option.ratio === 'number'
            ? `${String(option.ratio)}x`
            : option.ratio
        const search = normalizeApiKeyGroupSearch(
          [
            label,
            family.name,
            ...family.aliases,
            option.value,
            option.label,
            option.desc,
            ratio,
            ...(option.models ?? []),
          ].join(' ')
        )
        return { option, family, label, search }
      })
      .sort(
        (a, b) =>
          familyRank(a.family) - familyRank(b.family) ||
          a.label.localeCompare(b.label)
      )
  }, [props.options, t])
  const byId = useMemo(
    () => new Map(entries.map((row) => [row.option.value, row])),
    [entries]
  )
  const saved = props.selected && byId.get(props.selected)
  const savedFamily =
    !props.onEdit && saved && !saved.option.disabled ? saved.family.name : null
  const current = filter ?? { ...initial, family: savedFamily }
  const { query, only, family } = current
  const terms = normalizeApiKeyGroupSearch(query).split(' ').filter(Boolean)
  const candidates = only
    ? pending.flatMap((id) => byId.get(id) ?? [])
    : entries
  const matches = candidates.filter((entry) =>
    terms.every((word) => entry.search.includes(word))
  )
  const counts = new Map<string, number>()
  for (const entry of matches) {
    counts.set(entry.family.name, (counts.get(entry.family.name) ?? 0) + 1)
  }
  const visible = matches.filter(
    (entry) => !family || entry.family.name === family
  )
  if (!only && sort) {
    visible.sort((a, b) => {
      if (sort === 'rate') {
        return (
          (rates.get(b.option.value) ?? -1) - (rates.get(a.option.value) ?? -1)
        )
      }
      const left =
        typeof a.option.ratio === 'number' ? a.option.ratio : Infinity
      const right =
        typeof b.option.ratio === 'number' ? b.option.ratio : Infinity
      return left - right
    })
  }
  const families = new Map(entries.map((entry) => [entry.family.name, entry]))
  const enabled = visible.filter(
    ({ option }) =>
      !option.disabled && (!full || pending.includes(option.value))
  )
  const requested = cursor ?? (query ? undefined : props.selected)
  const active =
    enabled.find((row) => row.option.value === requested) ?? enabled[0]
  const index = active ? visible.indexOf(active) : -1
  const invalid =
    pending.length !== new Set(pending).size ||
    pending.some((id) => !byId.has(id) || byId.get(id)?.option.disabled)
  const placeholder =
    props.onEdit || members
      ? t('Search by provider, group or model')
      : t('Search by provider or group')

  function browse(next: Filter) {
    positions.current.set(JSON.stringify(current), list.current?.scrollTop ?? 0)
    setExpanded(false)
    setCursor(undefined)
    setFilter(next)
  }
  function search(next: string) {
    const scope = only ? 'selected' : 'all'
    if (!query) previousSearch.current[scope] = current
    if (!next) browse(previousSearch.current[scope])
    else browse({ ...current, query: next, family: query ? family : null })
  }
  useLayoutEffect(() => {
    const node = list.current
    if (!node) return
    if (filter) {
      node.scrollTop = positions.current.get(JSON.stringify(filter)) ?? 0
    } else if (props.selected) {
      node
        .querySelector('[data-current]')
        ?.scrollIntoView?.({ block: 'nearest' })
    }
  }, [filter, props.selected, savedFamily])
  useLayoutEffect(() => {
    rail.current
      ?.querySelector('[aria-pressed=true]')
      ?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [family, expanded])
  function choose(id: string) {
    if (members?.draft?.saving) return
    if (!members) {
      props.onSelect?.(id)
      return
    }
    if (pending.includes(id)) {
      setPending(pending.filter((value) => value !== id))
    } else if (!full) setPending([...pending, id])
    setCursor(id)
  }
  function navigate(event: KeyboardEvent<HTMLInputElement>) {
    if (event.key === 'Enter') {
      event.preventDefault()
      if (active && !props.statusContent) choose(active.option.value)
      return
    }
    if (!active || !list.current || props.statusContent) return
    if (
      !['ArrowDown', 'ArrowUp', 'PageDown', 'PageUp', 'Home', 'End'].includes(
        event.key
      )
    ) {
      return
    }
    if (query && ['Home', 'End'].includes(event.key)) return
    event.preventDefault()
    const position = enabled.indexOf(active)
    const node = list.current
    const page = Math.max(
      1,
      Math.floor(
        node.clientHeight /
          (node.querySelector<HTMLElement>('[role=option]')?.offsetHeight || 46)
      )
    )
    let target = position
    switch (event.key) {
      case 'ArrowDown':
        target = (target + 1) % enabled.length
        break
      case 'ArrowUp':
        target = (target + enabled.length - 1) % enabled.length
        break
      case 'PageDown':
        target += page
        break
      case 'PageUp':
        target -= page
        break
      case 'Home':
        target = 0
        break
      case 'End':
        target = enabled.length - 1
        break
    }
    const next = enabled[Math.max(0, Math.min(target, enabled.length - 1))]
    setCursor(next.option.value)
    const rows = node.querySelectorAll<HTMLElement>('[role=option]')
    const row = rows[visible.indexOf(next)]
    if (event.key.startsWith('Page')) {
      node.scrollTop += row.offsetTop - rows[index].offsetTop
    }
    row.scrollIntoView?.({ block: 'nearest' })
  }

  function providerButton(
    name: string | null,
    label: string,
    count: number,
    provider?: ApiKeyGroupFamily
  ) {
    return (
      <button
        key={name ?? 'all'}
        type='button'
        aria-pressed={family === name}
        disabled={name !== null && !count}
        onClick={() => browse({ ...current, family: name })}
      >
        <ApiKeyGroupBrand family={provider} size={15} />
        {label}
        <small aria-hidden>{count}</small>
      </button>
    )
  }

  const sections = new Map<string, ReactNode[]>()
  visible.forEach((entry, i) => {
    const category = sort ? t('Groups') : entry.label
    const key = only ? t('Selected groups') : category
    const section = sections.get(key) ?? []
    const checked = members
      ? pending.includes(entry.option.value)
      : props.selected === entry.option.value
    section.push(
      <GroupRow
        key={entry.option.value}
        id={`${listId}-${i}`}
        entry={entry}
        active={entry === active}
        highlight={!!cursor || !!query}
        terms={terms}
        checked={checked}
        position={pending.indexOf(entry.option.value) + 1}
        multiple={!!members}
        disabled={
          !!members?.draft?.saving ||
          !!entry.option.disabled ||
          (full && !checked)
        }
        onSelect={choose}
      />
    )
    sections.set(key, section)
  })

  return (
    <>
      <div className='kgrp-toolbar'>
        <Dialog.Close aria-label={t('Back')}>
          <ArrowLeft size={20} />
        </Dialog.Close>
        <Dialog.Title>
          {members ? t('Group failover order') : t('Select a group')}
        </Dialog.Title>
        {props.keyName && (
          <code title={props.keyName} className='keys-token-name'>
            {props.keyName}
          </code>
        )}
        {members?.draft && (
          <button
            type='button'
            disabled={members.draft.saving}
            onClick={() => {
              browse(initial)
              members.draft?.onSingle()
            }}
          >
            {t('Switch to a single group')}
          </button>
        )}
        {members && (
          <button
            type='button'
            aria-pressed={only}
            disabled={!pending.length && !only}
            onClick={() => {
              if (!only) previousList.current = current
              browse(only ? previousList.current : { ...initial, only: true })
            }}
          >
            <ListChecks size={16} />
            {only ? t('Back to list') : t('Selected only')}
          </button>
        )}
      </div>
      <div className='kgrp-findbar'>
        <Search size={17} aria-hidden />
        <input
          ref={input}
          value={query}
          autoComplete='off'
          placeholder={placeholder}
          aria-label={placeholder}
          role='combobox'
          aria-expanded
          aria-controls={listId}
          aria-autocomplete='list'
          aria-activedescendant={
            !props.statusContent && index >= 0
              ? `${listId}-${index}`
              : undefined
          }
          onKeyDown={navigate}
          onChange={(event) => search(event.currentTarget.value)}
        />
        <span role='status'>
          {t('{{groups}} groups', { groups: visible.length })}
        </span>
        {query ? (
          <button
            type='button'
            aria-label={t('Clear search')}
            onClick={() => {
              search('')
              input.current?.focus()
            }}
          >
            <X size={16} />
          </button>
        ) : (
          <kbd aria-hidden>/</kbd>
        )}
      </div>
      <div className='kgrp-body'>
        {!props.statusContent && entries.length > 0 && (
          <div className='kgrp-side'>
            <div className='kgrp-side-label'>{t('Provider')}</div>
            <div
              ref={rail}
              role='group'
              aria-label={t('Provider')}
              className='kgrp-rail'
              data-expanded={expanded || undefined}
            >
              {providerButton(null, t('All'), matches.length)}
              {[...families.values()].map(({ family: item, label }) =>
                providerButton(
                  item.name,
                  label,
                  counts.get(item.name) ?? 0,
                  item
                )
              )}
            </div>
            <button
              type='button'
              aria-expanded={expanded}
              aria-label={t('Provider')}
              onClick={() => setExpanded(!expanded)}
            >
              <ChevronDown size={16} />
            </button>
          </div>
        )}
        <div className='kgrp-results'>
          <div className='kgrp-columns'>
            <span>{only ? t('Selected groups') : t('Group')}</span>
            <button
              type='button'
              className='keys-sort'
              aria-pressed={sort === 'ratio'}
              onClick={() => setSort(sort === 'ratio' ? undefined : 'ratio')}
            >
              {t('Ratio')} ↑
            </button>
            <button
              type='button'
              aria-pressed={sort === 'rate'}
              onClick={() => setSort(sort === 'rate' ? undefined : 'rate')}
            >
              {t('5-minute success rate')} ↓
            </button>
            <button
              type='button'
              aria-expanded={details}
              aria-label={t('Group status guide')}
              onClick={() => setDetails(!details)}
            >
              <Info size={13} />
            </button>
          </div>
          {details && (
            <p className='kgrp-details'>
              {t(
                'Bars show the last 16 requests from left to right. Long green bars are successes, short orange bars are failures, and gray dots indicate missing samples. The success rate is calculated across all requests in the last 5 minutes.'
              )}
            </p>
          )}
          {props.statusContent}
          {!props.statusContent && !visible.length && (
            <div className='kgrp-empty'>
              <Search size={20} />
              {t('No group found.')}
              {entries.length > 0 && (
                <button type='button' onClick={() => browse(initial)}>
                  {t('Show all groups')}
                </button>
              )}
            </div>
          )}
          <div
            ref={list}
            id={listId}
            className='kgrp-list'
            role='listbox'
            aria-label={t('Groups')}
            aria-multiselectable={!!members}
          >
            {!props.statusContent &&
              Array.from(sections, ([name, rows]) => (
                <div key={name} role='group' aria-label={name}>
                  {rows}
                </div>
              ))}
          </div>
        </div>
      </div>
      {members ? (
        <div className='kgrp-selection'>
          <div className='keys-priority' inert={members.draft?.saving}>
            <strong>
              {t('Priority order')} · {pending.length} / {members.maxCount}
            </strong>
            {!pending.length && (
              <p>{t('Select groups in order of priority.')}</p>
            )}
            <Reorder.Group axis='y' values={pending} onReorder={setPending}>
              {pending.map((group, index) => (
                <CustomGroupOrderItem
                  key={group}
                  group={group}
                  option={byId.get(group)?.option}
                  studio
                  retry={retry}
                  index={index}
                  count={pending.length}
                  onMove={(i, dir) => {
                    const next = [...pending]
                    const target = dir === 'up' ? i - 1 : i + 1
                    if (target < 0 || target >= next.length) return
                    next.splice(target, 0, ...next.splice(i, 1))
                    setPending(next)
                  }}
                  onRemove={choose}
                />
              ))}
            </Reorder.Group>
            {members.draft && (
              <>
                <label className='keys-retry'>
                  {t('Automatically switch to a backup on failure')}
                  <Switch checked={retry} onCheckedChange={setRetry} />
                </label>
                <CustomGroupRoutes
                  studio
                  groups={pending}
                  options={props.options}
                  modelMatchNames={members.draft.modelMatchNames}
                  modelLimits={members.draft.modelLimits}
                  retry={retry}
                />
              </>
            )}
          </div>
          <div className='kgrp-actions'>
            <strong role='status'>
              {t('Selected {{total}} / {{limit}}', {
                total: pending.length,
                limit: members.maxCount,
              })}
            </strong>
            <span data-warning={full || invalid || undefined}>
              {full
                ? t('Remove a group to add another.')
                : t('Drag to reorder')}
            </span>
            <Dialog.Close
              render={<Button type='button' size='sm' variant='outline' />}
            >
              {t('Cancel')}
            </Dialog.Close>
            <Button
              type='button'
              size='sm'
              disabled={
                members.draft?.saving ||
                members.draft?.refreshing ||
                !!props.statusContent ||
                !pending.length ||
                pending.length > members.maxCount ||
                invalid
              }
              onClick={() => members.onConfirm(pending, retry)}
            >
              {members.draft?.immediate ? t('Save order') : t('Done')}
            </Button>
          </div>
        </div>
      ) : (
        <div className='kgrp-foot'>
          {props.onEdit && (
            <button
              type='button'
              aria-label={
                props.customCount === undefined
                  ? t('Custom group routing')
                  : undefined
              }
              onClick={props.onEdit}
            >
              <Layers size={16} />
              {props.customCount === undefined
                ? t('Set up automatic failover')
                : t('Edit routing · {{groups}} groups', {
                    groups: props.customCount,
                  })}
              <ChevronRight size={16} />
            </button>
          )}
          <span className='kgrp-hints' aria-hidden>
            <kbd>↑ ↓</kbd>
            {t('Browse')}
            <kbd>Enter</kbd>
            {t('Select')}
            <kbd>Esc</kbd>
            {t('Back')}
          </span>
        </div>
      )}
    </>
  )
}

function GroupRow(props: {
  entry: Entry
  id: string
  active: boolean
  highlight: boolean
  terms: string[]
  checked: boolean
  multiple: boolean
  position: number
  disabled: boolean
  onSelect: (id: string) => void
}) {
  const { t } = useTranslation()
  const { option, family } = props.entry
  const models = option.models ?? []
  const matches = models.filter((model) =>
    props.terms.some((term) => normalizeApiKeyGroupSearch(model).includes(term))
  )
  let desc = option.desc || (option.value !== option.label ? option.value : '')
  if ((props.multiple || !desc || desc === option.value) && models.length) {
    desc = models.join(' · ')
  }
  if (matches.length) desc = matches.join(' · ')
  return (
    <button
      role='option'
      type='button'
      tabIndex={-1}
      className='kgrp-row'
      id={props.id}
      data-current={props.checked || undefined}
      data-selected={props.highlight && props.active}
      aria-selected={props.multiple ? props.checked : props.active}
      disabled={props.disabled}
      aria-disabled={props.disabled}
      onMouseDown={(event) => event.preventDefault()}
      onClick={() => props.onSelect(option.value)}
    >
      <span className='kgrp-name'>
        <ApiKeyGroupBrand family={family} size={15} />
        <span className='kgrp-row-copy'>
          <span className='kgrp-row-title' title={option.value}>
            {option.label}
          </span>
          <span className='kgrp-desc' title={desc}>
            {desc}
          </span>
        </span>
      </span>
      <span className='kgrp-price'>
        {option.walletRatio != null && <del>{option.walletRatio}×</del>}
        <ApiKeyGroupRatio ratio={option.ratio} />
      </span>
      {!option.disabled && <ApiKeyGroupSignal group={option.value} />}
      <span className='kgrp-tick' data-box={props.multiple || undefined}>
        {props.checked && (
          <>
            {props.multiple ? <b>#{props.position}</b> : <Check size={14} />}
            <span className='sr-only'>{t('selected')}</span>
          </>
        )}
      </span>
    </button>
  )
}

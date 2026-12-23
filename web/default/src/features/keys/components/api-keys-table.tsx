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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { getRouteApi } from '@tanstack/react-router'
import { flexRender } from '@tanstack/react-table'
import { Search, SlidersHorizontal, X, Loader2 } from 'lucide-react'
import { useEffect, useState, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  DataTablePagination,
  DataTableViewOptions,
  useDataTable,
} from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { useConsoleContract } from '@/hooks/use-console-contract'
import { useDebounce } from '@/hooks/use-debounce'
import { useMediaQuery } from '@/hooks/use-media-query'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import type { UserGroupInfo } from '@/lib/group-display'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getApiKey, getApiKeys, searchApiKeys } from '../api'
import {
  API_KEY_STATUS,
  API_KEY_STATUS_OPTIONS,
  ERROR_MESSAGES,
} from '../constants'
import { filterLegacyTokens, getLegacyTokens } from '../lib/legacy-token-search'
import { ApiKeyGroupsProvider } from './api-key-group-cell'
import { useApiKeysColumns } from './api-keys-columns'
import { ApiKeysMobileList } from './api-keys-mobile-list'
import { useApiKeys } from './api-keys-provider'
import { DataTableBulkActions } from './data-table-bulk-actions'

const route = getRouteApi('/_authenticated/keys/')
const API_KEYS_COLUMN_VISIBILITY_STORAGE_KEY = 'api-keys:column-visibility'

export function ApiKeysTable() {
  const { t } = useTranslation()
  const { refreshTrigger } = useApiKeys()
  const [now, setNow] = useState(() => Date.now())
  const columns = useApiKeysColumns(now)

  useEffect(() => {
    const intervalId = window.setInterval(() => {
      setNow(Date.now())
    }, 30_000)

    return () => window.clearInterval(intervalId)
  }, [])

  const search = route.useSearch()
  const navigate = route.useNavigate()
  const { pagination, onPaginationChange, ensurePageInRange } =
    useTableUrlState({
      search,
      navigate,
      pagination: { defaultPage: 1, defaultPageSize: 20 },
    })
  const mobile = useMediaQuery('(max-width: 1180px)')
  const input = useRef<HTMLInputElement>(null)
  const [text, setText] = useState(search.filter ?? '')
  const [token, setToken] = useState(search.token ?? '')
  const q = useDebounce(text.trim(), 400)
  const keyFilter = useDebounce(token.trim(), 400)
  const statuses = search.status?.map(Number) ?? []
  const routing = search.routing
  const attention = search.attention
  const shouldSearch = Boolean(
    q || keyFilter || statuses.length || routing || attention
  )
  const {
    created,
    setCreated,
    resolveRealKey,
    setResolvedKey,
    setOpen,
    setCurrentRow,
    loadingKeys,
  } = useApiKeys()
  const [createdId, setCreatedId] = useState<number>()
  const recent = created.find((item) => item.id === createdId) ?? created[0]
  const resetPage = () =>
    void navigate({
      replace: true,
      search: (prev) => ({
        ...prev,
        page: undefined,
        filter: undefined,
        token: undefined,
      }),
    })
  useEffect(() => {
    function focus(event: KeyboardEvent) {
      if (
        event.key !== '/' ||
        event.defaultPrevented ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey ||
        event.isComposing ||
        document.querySelector(
          'dialog[open],[role="dialog"],[role="alertdialog"]'
        )
      ) {
        return
      }
      if (
        event.target instanceof Element &&
        event.target.closest('input,textarea,select,[contenteditable]')
      ) {
        return
      }
      event.preventDefault()
      input.current?.focus()
      input.current?.select()
    }
    document.addEventListener('keydown', focus)
    return () => document.removeEventListener('keydown', focus)
  }, [])

  const { contract, loading: contractLoading } = useConsoleContract()
  const client = useQueryClient()
  const userId = useAuthStore((s) => s.auth.user?.id)
  const legacy =
    shouldSearch &&
    !contractLoading &&
    !contract?.capabilities.includes('token_search_filters')
  const params = { p: pagination.pageIndex + 1, size: pagination.pageSize }
  const filters = {
    ...params,
    q,
    token: keyFilter,
    status: statuses,
    route: routing,
    attention,
  }
  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: ['keys', userId, refreshTrigger, legacy ? 'legacy' : filters],
    enabled: !shouldSearch || !contractLoading,
    queryFn: async ({ signal }) => {
      if (legacy) return getLegacyTokens(signal)
      const result = shouldSearch
        ? await searchApiKeys(filters)
        : await getApiKeys(params)
      if (!result.success) {
        throw createServerError(
          result,
          t(
            shouldSearch
              ? ERROR_MESSAGES.SEARCH_FAILED
              : ERROR_MESSAGES.LOAD_FAILED
          )
        )
      }
      return { items: result.data?.items ?? [], total: result.data?.total ?? 0 }
    },
    select: legacy
      ? (page) =>
          filterLegacyTokens(
            page.items,
            filters,
            client.getQueryData<{ data: Record<string, UserGroupInfo> }>([
              'user-groups',
            ])?.data
          )
      : undefined,
    gcTime: 0,
    placeholderData: (previousData) => previousData,
  })

  const { table } = useDataTable({
    data: data?.items ?? [],
    columns,
    enableRowSelection: true,
    getRowId: (row) => String(row.id),
    columnVisibilityStorageKey: API_KEYS_COLUMN_VISIBILITY_STORAGE_KEY,
    pagination,
    onPaginationChange,
    manualPagination: true,
    manualFiltering: true,
    totalCount: data?.total ?? 0,
    ensurePageInRange,
  })
  const columnVisibility = table.getState().columnVisibility
  useEffect(() => {
    // Restore the dates hidden by the previous default when adopting the combined time column.
    if (
      columnVisibility.activity_time === undefined &&
      columnVisibility.created_time === false &&
      columnVisibility.accessed_time === false &&
      columnVisibility.expired_time === false
    ) {
      table.setColumnVisibility((previous) => ({
        ...previous,
        activity_time: true,
        expired_time: true,
      }))
    }
  }, [columnVisibility, table])

  const headers = table.getHeaderGroups()[0].headers
  const rows = table.getRowModel().rows
  const routes = [
    ['', t('All')],
    ['custom', t('Multiple groups')],
    ['single', t('Single group')],
  ] as const
  const show = (id: string) => table.getColumn(id)?.getIsVisible()
  const selectHeader = headers.find((h) => h.column.id === 'select')
  const statusValue = attention ? 'attention' : (search.status?.[0] ?? '')
  const changeStatus = (value: string) =>
    void navigate({
      search: (prev) => ({
        ...prev,
        page: undefined,
        attention: value === 'attention' || undefined,
        status: /^[1-4]$/.test(value)
          ? [value as '1' | '2' | '3' | '4']
          : undefined,
      }),
    })
  const showTime = show('activity_time') || show('expired_time')
  const openRecent = async (importKey: boolean) => {
    const key = await resolveRealKey(recent.id)
    if (!key) return
    if (!importKey) {
      if (await copyToClipboard(key)) toast.success(t('Copied'))
      return
    }
    try {
      const result = await getApiKey(recent.id)
      if (!result.success || !result.data) {
        handleServerError(result)
        return
      }
      setResolvedKey(key)
      setCurrentRow(result.data)
      setOpen('cc-switch')
    } catch (err) {
      handleServerError(err)
    }
  }

  return (
    <section className='keys-ledger' aria-busy={isFetching}>
      <div className='keys-toolbar'>
        <label className='keys-search'>
          <Search size={15} />
          <input
            ref={input}
            type='search'
            autoComplete='off'
            maxLength={256}
            value={text}
            placeholder={t('Search tokens, groups or models')}
            aria-label={t('Search tokens, groups or models')}
            onChange={(e) => {
              setText(e.target.value)
              if (pagination.pageIndex || search.filter) resetPage()
            }}
          />
          <kbd>/</kbd>
        </label>
        <div className='keys-seg'>
          {routes.map(([id, label]) => (
            <button
              key={id}
              type='button'
              aria-pressed={id ? routing === id : !routing && !statusValue}
              onClick={() =>
                void navigate({
                  search: (prev) => ({
                    ...prev,
                    routing: id || undefined,
                    ...(id ? {} : { status: undefined, attention: undefined }),
                    page: undefined,
                  }),
                })
              }
            >
              {label}
            </button>
          ))}
          <button
            type='button'
            aria-pressed={statusValue === '2'}
            onClick={() => changeStatus(statusValue === '2' ? '' : '2')}
          >
            {t('Disabled')}
          </button>
        </div>
        <Popover>
          <PopoverTrigger
            render={
              <Button
                variant='outline'
                size='icon-sm'
                aria-label={t('Filters')}
                className='keys-filter'
                data-active={!!token || (!!statusValue && statusValue !== '2')}
              />
            }
          >
            <SlidersHorizontal size={15} />
          </PopoverTrigger>
          <PopoverContent align='end' className='grid gap-3'>
            <select
              className='border-input bg-background rounded-md border px-2 py-1.5 text-sm'
              aria-label={t('Status')}
              value={statusValue}
              onChange={(e) => changeStatus(e.target.value)}
            >
              <option value=''>{t('Status')}</option>
              {API_KEY_STATUS_OPTIONS.map((item) => (
                <option key={item.value} value={item.value}>
                  {t(item.label)}
                </option>
              ))}
              <option value='attention'>
                {t('Exhausted or expiring within 7 days')}
              </option>
            </select>

            <Input
              type='search'
              autoComplete='off'
              aria-label={t('Filter by API key...')}
              placeholder={t('Filter by API key...')}
              value={token}
              onChange={(e) => {
                setToken(e.target.value)
                if (pagination.pageIndex || search.token) resetPage()
              }}
            />
          </PopoverContent>
        </Popover>
        {!mobile && <DataTableViewOptions table={table} />}
        <span className='keys-count' role='status'>
          {isFetching ? (
            <Loader2 className='size-4 animate-spin' />
          ) : (
            t('Showing {{shown}} / {{total}}', {
              shown: rows.length,
              total: data?.total ?? 0,
            })
          )}
        </span>
      </div>
      {legacy && (q || keyFilter) && (
        <p className='text-muted-foreground px-4 py-2 text-xs' role='status'>
          {t('This server only supports searching by the visible key prefix.')}
        </p>
      )}
      {recent && (
        <div className='keys-banner'>
          <strong>{t('New token created')}</strong>
          {created.length > 1 ? (
            <select
              aria-label={t('API Key')}
              value={recent.id}
              onChange={(e) => setCreatedId(Number(e.target.value))}
            >
              {created.map((item) => (
                <option key={item.id} value={item.id}>
                  {item.name}
                </option>
              ))}
            </select>
          ) : (
            <span>{recent.name}</span>
          )}
          <Button
            size='sm'
            variant='outline'
            disabled={loadingKeys[recent.id]}
            onClick={() => void openRecent(false)}
          >
            {t('Copy full key')}
          </Button>
          <Button
            size='sm'
            className='keys-connect'
            disabled={loadingKeys[recent.id]}
            onClick={() => void openRecent(true)}
          >
            {t('Quick import to CC Switch')}
          </Button>
          <Button
            size='icon-sm'
            variant='ghost'
            aria-label={t('Close')}
            onClick={() => setCreated([])}
          >
            <X />
          </Button>
        </div>
      )}
      <DataTableBulkActions table={table} />
      {error ? (
        <div role='alert' className='p-4'>
          {error.message}{' '}
          <Button variant='outline' onClick={() => void refetch()}>
            {t('Retry')}
          </Button>
        </div>
      ) : null}
      <ApiKeyGroupsProvider
        enabled={!error && rows.length > 0 && (mobile || !!show('group'))}
      >
        {!error && mobile && (
          <ApiKeysMobileList table={table} isLoading={isLoading} now={now} />
        )}
        {!error && !mobile && (
          <table className='keys-table'>
            <thead>
              <tr>
                <th className='keys-select'>
                  {selectHeader &&
                    flexRender(
                      selectHeader.column.columnDef.header,
                      selectHeader.getContext()
                    )}
                </th>
                <th>{t('Token and key')}</th>
                {show('group') && <th className='keys-group'>{t('Group')}</th>}
                {show('quota') && (
                  <th className='keys-quota'>
                    {
                      headers.find((h) => h.column.id === 'quota')?.column
                        .columnDef.header as string
                    }
                  </th>
                )}
                {showTime && (
                  <th className='keys-time'>{t('Activity / expiry')}</th>
                )}
                <th className='keys-ops'>{t('CC Switch and actions')}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => {
                const item = row.original
                const cells = new Map(
                  row.getVisibleCells().map((cell) => [cell.column.id, cell])
                )
                function field(id: string) {
                  const cell = cells.get(id)
                  return (
                    cell &&
                    flexRender(cell.column.columnDef.cell, cell.getContext())
                  )
                }
                return (
                  <tr
                    key={row.id}
                    data-selected={row.getIsSelected()}
                    data-disabled={item.status !== API_KEY_STATUS.ENABLED}
                  >
                    <td>{field('select')}</td>
                    <td>
                      <div className='keys-name'>
                        {field('name')}
                        {field('status')}
                      </div>
                      {field('key')}
                      <div className='keys-tags'>
                        {item.model_limits_enabled &&
                          item.model_limits &&
                          field('model_limits')}
                        {item.allow_ips?.trim() && field('allow_ips')}
                        {item.video_webhook && (
                          <span>{t('Video webhook')}</span>
                        )}
                        {item.allow_user_quota_query && (
                          <span>{t('Quota query')}</span>
                        )}
                      </div>
                    </td>
                    {show('group') && <td>{field('group')}</td>}
                    {show('quota') && <td>{field('quota')}</td>}
                    {showTime && (
                      <td className='keys-dates'>
                        {field('activity_time')}
                        {field('expired_time')}
                      </td>
                    )}
                    <td>{field('actions')}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}
      </ApiKeyGroupsProvider>
      {!mobile && !error && !rows.length && (
        <div className='p-6 text-center'>
          {isLoading ? t('Loading...') : t('No API Keys Found')}
        </div>
      )}
      <div className='keys-page'>
        <DataTablePagination table={table} />
      </div>
    </section>
  )
}

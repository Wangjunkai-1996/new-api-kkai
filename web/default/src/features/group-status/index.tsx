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
import { useQuery } from '@tanstack/react-query'
import { AlertTriangle, RefreshCw, SearchX, Signal } from 'lucide-react'
import { useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Main } from '@/components/layout/components/main'
import { Alert, AlertAction, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { isCovered } from '@/features/quality/schema'
import { useAuthStore } from '@/stores/auth-store'

import { groupStatusQueryOptions } from './api'
import { GroupStatusList } from './components/group-status-list'
import { GroupStatusSkeleton } from './components/group-status-skeleton'
import { GroupStatusToolbar } from './components/group-status-toolbar'
import { filterGroupDirectory, indexGroupDirectory } from './directory'
import type { GroupStatusFilter, GroupStatusWindow } from './types'

import './page.css'

type GroupFilters = {
  covered?: boolean
  onCoveredChange?: (active: boolean) => void
}
export function GroupStatusPage(props: GroupFilters) {
  const identity = useAuthStore(({ auth }) =>
    [auth.user?.id, auth.user?.role, auth.session?.sid].join('/')
  )
  return <GroupDirectory {...props} key={identity} />
}

function GroupDirectory(props: GroupFilters) {
  const [onlyCovered, setOnlyCovered] = useState(false)
  const covered = props.covered ?? onlyCovered
  const changeCoverage = props.onCoveredChange ?? setOnlyCovered
  const { t } = useTranslation()
  const [window, setWindow] = useState<GroupStatusWindow>('now')
  const [filters, setFilters] = useState<{
    query: string
    status: GroupStatusFilter
    family: string
  }>({ query: '', status: 'all', family: 'all' })
  const [expanded, setExpanded] = useState<string | null>(null)
  const searchRef = useRef<HTMLInputElement>(null)
  const query = useQuery(groupStatusQueryOptions(window))
  const directory = useMemo(
    () => indexGroupDirectory(query.data?.groups ?? [], window),
    [query.data?.groups, window]
  )
  const candidates = useMemo(
    () =>
      filterGroupDirectory(
        directory,
        filters.query,
        filters.status,
        filters.family
      ),
    [directory, filters]
  )
  const eligible = candidates.filter((row) => isCovered(row.group.quality))
  const matches = covered ? eligible : candidates
  if (
    expanded !== null &&
    !matches.some((row) => row.group.group === expanded)
  ) {
    setExpanded(null)
  }

  function changeFilters(update: Partial<typeof filters>) {
    setFilters({ ...filters, ...update })
    setExpanded(null)
  }
  function resetFilters() {
    if (covered) changeCoverage(false)
    changeFilters({ query: '', status: 'all', family: 'all' })
    searchRef.current?.focus()
  }
  function refresh() {
    void query.refetch()
  }

  return (
    <Main>
      <div className='gs-page'>
        <section className='gs-directory'>
          <GroupStatusToolbar
            covered={covered}
            onCoveredChange={changeCoverage}
            eligible={eligible.length}
            showCoverage={
              covered || directory.rows.some((row) => row.group.quality != null)
            }
            window={window}
            result={query.data}
            isError={query.isError}
            onWindowChange={(next) => {
              setWindow(next)
              setExpanded(null)
            }}
            isFetching={query.isFetching}
            onRefresh={refresh}
            counts={directory.counts}
            matched={matches.length}
            showFilters={directory.counts.all > 0}
            query={filters.query}
            onQueryChange={(value) => changeFilters({ query: value })}
            status={filters.status}
            onStatusChange={(value) => changeFilters({ status: value })}
            family={filters.family}
            families={directory.families}
            onFamilyChange={(value) => changeFilters({ family: value })}
            onReset={resetFilters}
            searchRef={searchRef}
          />
          {query.isError && query.data && (
            <Alert variant='destructive' className='mb-3'>
              <AlertTriangle aria-hidden='true' />
              <AlertDescription>
                {t('Refresh failed. Showing the latest available data.')}
              </AlertDescription>
              <AlertAction>
                <Button
                  variant='ghost'
                  size='icon-xs'
                  aria-label={t('Retry')}
                  disabled={query.isFetching}
                  onClick={refresh}
                >
                  <RefreshCw />
                </Button>
              </AlertAction>
            </Alert>
          )}
          {query.isPending && (
            <div role='status'>
              <span className='sr-only'>{t('Loading group status…')}</span>
              <GroupStatusSkeleton />
            </div>
          )}
          {query.isError && !query.data && (
            <ErrorState
              title={t('Failed to load group status')}
              description={query.error.message}
              onRetry={refresh}
            />
          )}
          {query.data && directory.counts.all === 0 && (
            <EmptyState
              icon={Signal}
              title={t('No groups available')}
              description={t('No usable groups are currently assigned.')}
              bordered
            />
          )}
          {directory.counts.all > 0 && matches.length === 0 && (
            <EmptyState
              icon={SearchX}
              title={t('No matching groups')}
              description={t('Try changing your search or filters.')}
              action={
                <Button variant='outline' onClick={resetFilters}>
                  {t('Reset filters')}
                </Button>
              }
              bordered
            />
          )}
          {matches.length > 0 && (
            <GroupStatusList
              rows={matches}
              window={window}
              expanded={expanded}
              onExpand={setExpanded}
            />
          )}
        </section>
      </div>
    </Main>
  )
}

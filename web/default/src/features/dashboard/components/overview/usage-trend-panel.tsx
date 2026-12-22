import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { ChartNoAxesCombined, RefreshCw } from 'lucide-react'
import { lazy, Suspense, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import {
  OVERVIEW_CHART_PREFERENCES,
  TIME_GRANULARITY_OPTIONS,
  TIME_RANGE_PRESETS,
} from '@/features/dashboard/constants'
import {
  buildDefaultDashboardFilters,
  resolveDashboardTimeRange,
} from '@/features/dashboard/lib/filters'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatQuota } from '@/lib/format'

import { ModelsFilter } from '../models/models-filter-dialog'
import { overviewUsageOptions } from './overview-usage'

const UsageTrendCharts = lazy(() => import('./usage-trend-charts'))

export function UsageTrendPanel(props: {
  userId: number
  role: number
  host: string
  isAdmin: boolean
  hidden?: boolean
  showGuide?: boolean
  showStudio?: boolean
}) {
  const { t, i18n } = useTranslation()
  const [filters, setFilters] = useState(() =>
    buildDefaultDashboardFilters(OVERVIEW_CHART_PREFERENCES)
  )
  const [metric, setMetric] = useState<'count' | 'quota'>('quota')
  const [chart, setChart] = useState<'bar' | 'area'>('bar')
  const presetDays = filters.presetDays
  const granularity =
    filters.time_granularity ??
    OVERVIEW_CHART_PREFERENCES.defaultTimeGranularity
  const username = props.isAdmin ? filters.username?.trim() : undefined
  const rangeSelection = useMemo(
    () => presetDays ?? resolveDashboardTimeRange(filters),
    [filters, presetDays]
  )
  const query = useQuery(
    overviewUsageOptions({
      userId: props.userId,
      role: props.role,
      host: props.host,
      isAdmin: props.isAdmin,
      username,
      rangeSelection,
    })
  )
  const snapshot = query.data
  const currentFilters = useMemo(() => {
    if (presetDays === undefined || !snapshot) return filters
    return {
      ...filters,
      start_timestamp: new Date(snapshot.range.start_timestamp * 1000),
      end_timestamp: new Date(snapshot.range.end_timestamp * 1000),
    }
  }, [filters, presetDays, snapshot])
  const rangeLabel = TIME_RANGE_PRESETS.find(
    (preset) => preset.days === presetDays
  )?.label
  const granularityLabel =
    TIME_GRANULARITY_OPTIONS.find((option) => option.value === granularity)
      ?.label ?? TIME_GRANULARITY_OPTIONS[0].label
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const loading = (
    <Skeleton role='status' aria-label={t('Loading')} className='h-64 w-full' />
  )

  return (
    <section className='surface chart-panel'>
      <header className='panel-bar'>
        <div>
          <h3 className='panel-h2'>{t('Spend and request trends')}</h3>
          <p className='soft'>
            {rangeLabel ? t(rangeLabel) : t('Custom Time Range')} ·{' '}
            {t(granularityLabel)}
            {username && ` · ${username}`}
          </p>
        </div>
        <div className='flex flex-wrap items-center gap-2'>
          <div className='seg' role='group' aria-label={t('Time Range')}>
            {TIME_RANGE_PRESETS.filter((preset) => preset.days !== 14).map(
              (preset) => (
                <button
                  type='button'
                  key={preset.days}
                  className='seg-btn'
                  aria-pressed={presetDays === preset.days}
                  onClick={() =>
                    setFilters({
                      ...buildDefaultDashboardFilters({
                        ...OVERVIEW_CHART_PREFERENCES,
                        defaultTimeRangeDays: preset.days,
                        defaultTimeGranularity:
                          preset.days === 1 ? 'hour' : 'day',
                      }),
                      username,
                    })
                  }
                >
                  {preset.days === 1
                    ? t('24 hours')
                    : t('{{days}} days', { days: preset.days })}
                </button>
              )
            )}
          </div>
          <div className='seg' role='group' aria-label={t('Metric')}>
            <button
              type='button'
              className='seg-btn'
              aria-pressed={metric === 'quota'}
              onClick={() => setMetric('quota')}
            >
              {t('Spend')}
            </button>
            <button
              type='button'
              className='seg-btn'
              aria-pressed={metric === 'count'}
              onClick={() => setMetric('count')}
            >
              {t('Requests')}
            </button>
          </div>
          <div className='seg' role='group' aria-label={t('Chart type')}>
            <button
              type='button'
              className='seg-btn'
              aria-pressed={chart === 'bar'}
              onClick={() => setChart('bar')}
            >
              {t('Stacked bars')}
            </button>
            <button
              type='button'
              className='seg-btn'
              aria-pressed={chart === 'area'}
              onClick={() => setChart('area')}
            >
              {t('Smooth curve')}
            </button>
          </div>
          <ModelsFilter
            preferences={OVERVIEW_CHART_PREFERENCES}
            currentFilters={currentFilters}
            allowUsernameFilter={props.isAdmin}
            onFilterChange={setFilters}
            onReset={() =>
              setFilters(
                buildDefaultDashboardFilters(OVERVIEW_CHART_PREFERENCES)
              )
            }
            titleKey='Model Analytics Filters'
            descriptionKey='Filter the model analytics view by time range and user.'
          />
          <Button
            type='button'
            variant='outline'
            size='sm'
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
          >
            <RefreshCw aria-hidden='true' data-icon='inline-start' />
            {query.isRefetching ? t('Refreshing...') : t('Refresh')}
          </Button>
        </div>
      </header>
      {query.isPending && loading}
      {query.isError && (
        <div
          role='alert'
          className='flex flex-wrap items-center gap-2 p-4 text-sm'
        >
          {snapshot
            ? t('Refresh failed. Showing the latest available data.')
            : t('Failed to load usage statistics')}
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
          >
            {t('Retry')}
          </Button>
        </div>
      )}
      {snapshot && (
        <>
          <dl className='chart-kpi-row'>
            {[
              [
                t('Quota'),
                props.hidden ? '••••' : formatQuota(snapshot.stats.totalQuota),
              ],
              [
                t('Request Count'),
                formatNumber(snapshot.stats.totalCount, locale),
              ],
              [t('Tokens'), formatNumber(snapshot.stats.totalTokens, locale)],
              [
                t('Cache read tokens'),
                formatNumber(snapshot.stats.totalCacheReadTokens, locale),
              ],
            ].map(([label, value]) => (
              <div key={label} className='chart-kpi'>
                <dt className='soft'>{label}</dt>
                <dd>
                  <strong>{value}</strong>
                </dd>
              </div>
            ))}
          </dl>
          {snapshot.rows.length ? (
            <Suspense fallback={loading}>
              <UsageTrendCharts
                rows={snapshot.rows}
                range={snapshot.range}
                granularity={granularity}
                metric={metric}
                chart={chart}
                hidden={props.hidden}
              />
            </Suspense>
          ) : (
            <div className='empty-zone'>
              <ChartNoAxesCombined
                size={32}
                aria-hidden
                className='text-[var(--cyan)]'
              />
              <strong role='status'>{t('No data available')}</strong>
              <p className='text-[var(--subtle)]'>
                {t('Model usage will appear here after your first request.')}
              </p>
              <div className='head-actions'>
                {props.showGuide && (
                  <Link className='btn-solid' to='/usage-guide'>
                    {t('Usage guide')}
                  </Link>
                )}
                {props.showStudio && (
                  <Link className='btn-line' to='/image-studio/create'>
                    {t('imageStudio.title')}
                  </Link>
                )}
              </div>
            </div>
          )}
        </>
      )}
    </section>
  )
}

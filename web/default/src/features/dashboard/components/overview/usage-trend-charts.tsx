import { VChart } from '@visactor/react-vchart'
import type { IAreaChartSpec, IBarChartSpec } from '@visactor/vchart'
import { Boxes } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useTheme } from '@/context/theme-provider'
import {
  aggregateChartUsage,
  type Usage,
} from '@/features/dashboard/lib/charts'
import type { QuotaDataItem } from '@/features/dashboard/types'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatQuota } from '@/lib/format'
import { getLobeIcon } from '@/lib/lobe-icon'
import { resolveModelProvider } from '@/lib/model-provider'
import { formatChartTime, type TimeGranularity } from '@/lib/time'
import { VCHART_OPTION } from '@/lib/vchart'

const colors = [
  '#3b82f6',
  '#34d399',
  '#5ce1ff',
  '#e9c983',
  '#a78bfa',
  '#fb7185',
  '#8294b3',
]

function UsageTable(props: {
  rows: { name: string; time?: string; stamp?: number; value: number }[]
  format: (value: number) => string
  label: string
  metric: string
  trend?: boolean
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  return (
    <details onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>{t('Table view')}</summary>
      {open && (
        <div tabIndex={0} className='max-h-64 overflow-auto'>
          <table>
            <caption className='sr-only'>{props.label}</caption>
            <thead>
              <tr>
                {props.trend && <th scope='col'>{t('Time')}</th>}
                <th scope='col'>{t('Model')}</th>
                <th scope='col'>{props.metric}</th>
              </tr>
            </thead>
            <tbody>
              {props.rows.map((row) => (
                <tr key={`${row.stamp ?? 0}:${row.name}`}>
                  {props.trend && <td>{row.time}</td>}
                  <td>{row.name}</td>
                  <td className='mono'>{props.format(row.value)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </details>
  )
}

export default function UsageTrendCharts(props: {
  rows: QuotaDataItem[]
  granularity: TimeGranularity
  range: { start_timestamp: number; end_timestamp: number }
  metric?: 'quota' | 'count'
  chart?: 'bar' | 'area'
  hidden?: boolean
}) {
  const { t, i18n } = useTranslation()
  const { resolvedTheme } = useTheme()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const metric = props.metric ?? 'quota'
  const area = props.chart === 'area'
  const grouped = useMemo(
    () =>
      aggregateChartUsage(
        props.rows,
        'model_name',
        props.granularity,
        props.range
      ),
    [props.rows, props.granularity, props.range]
  )
  const chart = useMemo(() => {
    const dark = resolvedTheme === 'dark'
    const cyan = dark ? '#5ce1ff' : '#036fa6'
    const line = dark ? '#1b2a40' : '#e2e8f0'
    const muted = dark ? '#98abc7' : '#475569'
    const format = (value: number) => formatNumber(value, locale)
    const amount = (quota: number) =>
      props.hidden ? '••••' : formatQuota(quota)
    const display = metric === 'count' ? format : amount
    const ranking = [...grouped.totals].sort(
      (a, b) => b[1][metric] - a[1][metric]
    )
    const models = ranking.slice(0, 6).map(([name]) => name)
    const names = new Set(models)
    let other = t('Other')
    while (grouped.totals.has(other)) other += '*'
    if (ranking.length > models.length) models.push(other)
    const total =
      metric === 'quota'
        ? grouped.summary.totalQuota
        : grouped.summary.totalCount
    const buckets = new Map<number, Map<string, Usage>>()
    const sums = new Map<string, number>()
    const tableRows: {
      name: string
      time: string
      stamp: number
      value: number
    }[] = []
    const stacked = !area && metric === 'quota'
    const values = grouped.times.flatMap((time) => {
      const entries = grouped.buckets.get(time.TimeKey)
      const byModel = new Map<string, Usage>()
      let sum = 0
      for (const [name, usage] of entries ?? []) {
        const label = names.has(name) ? name : other
        const previous = byModel.get(label)
        byModel.set(
          label,
          previous
            ? {
                quota: previous.quota + usage.quota,
                count: previous.count + usage.count,
                tokens: previous.tokens + usage.tokens,
              }
            : usage
        )
        sums.set(label, (sums.get(label) ?? 0) + usage[metric])
        sum += usage[metric]
        tableRows.push({
          time: time.Time,
          stamp: time.TimeKey,
          name,
          value: usage[metric],
        })
      }
      buckets.set(time.TimeKey, byModel)
      if (!stacked) return [{ ...time, Model: t('Total'), Value: sum }]
      return models.map((Model) => ({
        ...time,
        Model,
        Value: byModel.get(Model)?.[metric] ?? 0,
      }))
    })
    const distribution = models.map((name, index) => {
      const value = sums.get(name) ?? 0
      return {
        name,
        value: display(value),
        color: colors[index],
        share: total ? (100 * value) / total : 0,
      }
    })
    const tooltip: IBarChartSpec['tooltip'] = {
      renderMode: 'canvas',
      activeType: 'dimension',
      style: {
        panel: {
          backgroundColor: dark ? '#080f1d' : '#ffffff',
          border: { color: line, radius: 9, width: 1 },
          padding: 10,
        },
        titleLabel: { fill: cyan, fontWeight: 700, fontSize: 12 },
        keyLabel: { fill: muted, fontSize: 11, maxWidth: 116 },
        valueLabel: {
          fill: dark ? '#f1f6ff' : '#0b1220',
          fontSize: 11,
          maxWidth: 208,
          multiLine: true,
        },
        spaceRow: 6,
      },
      dimension: {
        title: { value: { field: 'Time' } },
        content: [{ key: { field: 'Model' }, value: { field: 'Value' } }],
        updateContent: (items) => {
          const key = Number(items?.[0]?.datum?.TimeKey)
          const bucket = buckets.get(key)
          return models.flatMap((name) => {
            const usage = bucket?.get(name)
            if (!usage) return []
            return [
              {
                key: name,
                value: [
                  amount(usage.quota),
                  `${t('Requests')} ${format(usage.count)}`,
                  `${format(usage.tokens)}\u00a0${t('Tokens')}`,
                ].join(' · '),
              },
            ]
          })
        },
      },
    }
    const axes: IBarChartSpec['axes'] = [
      {
        orient: 'bottom',
        type: 'band',
        tick: { visible: false },
        domainLine: { style: { stroke: line } },
        label: {
          autoRotate: false,
          autoHide: true,
          style: { fill: muted, fontSize: 10 },
          formatMethod: (value) => {
            const date = formatChartTime(Number(value), props.granularity)
            return props.granularity === 'hour' && grouped.times.length <= 25
              ? date.slice(-5)
              : date
          },
        },
      },
      {
        orient: 'left',
        min: 0,
        tick: { tickCount: 5 },
        grid: { visible: true, style: { stroke: line, lineDash: [3, 4] } },
        label: {
          style: { fill: muted, fontSize: 10 },
          formatMethod: (value) => display(Number(value)),
        },
      },
    ]
    const shared = {
      data: [{ id: 'overview', values }],
      xField: 'TimeKey',
      yField: 'Value',
      theme: resolvedTheme,
      background: 'transparent',
      animation: false as const,
      padding: { left: 0, right: 6, top: 10, bottom: 0 },
      axes,
      tooltip,
      crosshair: {
        xField: {
          visible: true,
          line: {
            type: 'line' as const,
            style: { stroke: muted, lineDash: [3, 3] },
          },
        },
      },
    }
    const spec: IAreaChartSpec | IBarChartSpec = area
      ? {
          ...shared,
          type: 'area',
          color: [cyan],
          stack: false,
          line: { style: { curveType: 'catmullRom', lineWidth: 2.2 } },
          area: {
            style: {
              curveType: 'catmullRom',
              fill: {
                gradient: 'linear',
                x0: 0,
                y0: 0,
                x1: 0,
                y1: 1,
                stops: [
                  { offset: 0, color: `${cyan}44` },
                  { offset: 1, color: `${cyan}00` },
                ],
              },
            },
          },
          point: {
            visible: values.length <= 32,
            style: {
              size: 6,
              fill: dark ? '#080f1d' : '#fff',
              stroke: cyan,
              lineWidth: 2,
            },
          },
        }
      : {
          ...shared,
          type: 'bar',
          stack: stacked,
          seriesField: 'Model',
          color: stacked ? colors : [cyan],
          barMaxWidth: 30,
          bar: {
            style: {
              cornerRadius: [3, 3, 0, 0],
              fillOpacity: 0.9,
              stroke: dark ? '#080f1d' : '#fff',
              lineWidth: 1,
            },
          },
        }
    return {
      spec,
      distribution,
      display,
      tableRows,
      ranking: ranking.map(([name, usage]) => ({
        name,
        value: usage[metric],
      })),
      legend: stacked
        ? distribution
        : [
            {
              color: cyan,
              name: metric === 'count' ? t('Requests') : t('Spend'),
            },
          ],
    }
  }, [
    grouped,
    locale,
    metric,
    area,
    props.hidden,
    props.granularity,
    resolvedTheme,
    t,
  ])
  const metricLabel = metric === 'count' ? t('Count') : t('Spend')
  const breakdown =
    metric === 'count' ? t('Call Count Distribution') : t('Spend by model')
  return (
    <div className='chart-split'>
      <figure className='chart-canvas-col min-w-0'>
        <figcaption className='chart-legend'>
          {chart.legend.map((item) => (
            <span key={item.name} className='legend-item min-w-0'>
              <span
                className='legend-swatch shrink-0'
                style={{ background: item.color }}
              />
              <span className='truncate'>{item.name}</span>
            </span>
          ))}
        </figcaption>
        <div className='chart-stage' role='img' aria-label={t('Call Trend')}>
          <VChart
            key={`${metric}:${props.chart}:${props.hidden}`}
            spec={chart.spec}
            option={VCHART_OPTION}
          />
        </div>
        <UsageTable
          label={t('Call Trend')}
          trend
          rows={chart.tableRows}
          format={chart.display}
          metric={metricLabel}
        />
      </figure>
      <figure className='rank-col min-w-0'>
        <figcaption className='text-[12.5px] font-bold'>{breakdown}</figcaption>
        <div className='comp-bar' role='img' aria-label={breakdown}>
          {chart.distribution.map((row) => (
            <span
              key={row.name}
              style={{ width: `${row.share}%`, backgroundColor: row.color }}
            />
          ))}
        </div>
        <ul>
          {chart.distribution.map((row) => {
            const provider = resolveModelProvider(row.name)
            return (
              <li className='comp-row' key={row.name}>
                <span className='comp-left'>
                  {provider ? (
                    getLobeIcon(provider.icon, 16)
                  ) : (
                    <Boxes size={15} aria-hidden />
                  )}
                  <span className='comp-model' title={row.name}>
                    {row.name}
                  </span>
                </span>
                <span className='mono flex flex-wrap items-baseline gap-2'>
                  <strong>{row.value}</strong>
                  <span className='soft min-w-8 text-right'>
                    {Math.round(row.share)}%
                  </span>
                </span>
              </li>
            )
          })}
        </ul>
        <UsageTable
          label={breakdown}
          rows={chart.ranking}
          format={chart.display}
          metric={metricLabel}
        />
      </figure>
    </div>
  )
}

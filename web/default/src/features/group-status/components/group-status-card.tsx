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
import type { TFunction } from 'i18next'
import { ChevronDown, Clock3, Info, Layers3 } from 'lucide-react'
import { useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { beijing } from '@/features/quality/format'
import { formatPercent } from '@/lib/format'
import { getUserGroupDescription } from '@/lib/group-display'

import type { GroupDirectoryRow } from '../directory'
import { formatGroupDuration } from '../format'
import { getGroupSignalEvents } from '../signal'
import {
  getGroupStatusMessage,
  GROUP_STATUS_META,
  GROUP_EXPERIENCE_META,
} from '../status'
import type { GroupRecentEvent, GroupStatusWindow } from '../types'
import {
  GroupSignalBars,
  GroupSignalInspector,
  type GroupSignalHistory,
} from './group-signal-bars'

import './cards.css'

const monograms: Readonly<Record<string, string>> = {
  OpenAI: 'G',
  Gemini: '✦',
  GLM: 'Z',
}

function displayDuration(ms?: number) {
  return ms != null && Number.isFinite(ms) && ms > 0
    ? formatGroupDuration(ms)
    : '—'
}

function describeGroupRequests(
  events: GroupRecentEvent[] | null,
  t: TFunction
) {
  // Several requests can finish in the same second, even with identical timings.
  const occurrences = new Map<string, number>()
  return getGroupSignalEvents(events).map((event) => {
    const signature = [
      event.ts,
      event.status,
      event.ttft_ms,
      event.latency_ms,
    ].join('/')
    const occurrence = occurrences.get(signature) ?? 0
    occurrences.set(signature, occurrence + 1)
    const label = [
      Number.isFinite(event.ts) && event.ts > 0
        ? beijing(event.ts * 1000)
        : '—',
      event.status === 'success' ? t('Success') : t('Failure'),
      `${t('TTFT')}: ${displayDuration(event.ttft_ms)}`,
      `${t('Response Time')}: ${displayDuration(event.latency_ms)}`,
    ].join(' · ')
    return { key: `${signature}/${occurrence}`, status: event.status, label }
  })
}

function Percentage(props: { value: string }) {
  if (props.value === '-') return '—'
  if (!props.value.endsWith('%')) return props.value
  return (
    <>
      {props.value.slice(0, -1)}
      <small>%</small>
    </>
  )
}

export function GroupStatusCard(props: {
  row: GroupDirectoryRow
  window: GroupStatusWindow
  expanded: boolean
  onExpandedChange: (expanded: boolean) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const [showCacheHelp, setShowCacheHelp] = useState(false)
  const [requestKey, setRequestKey] = useState<string>()
  const [checkKey, setCheckKey] = useState<string>()
  const { group, label: displayName, family, evidence } = props.row
  const description = getUserGroupDescription(group, displayName)
  const status = evidence.status
  const statusLabel =
    status === 'unknown'
      ? t('No requests yet')
      : t(GROUP_STATUS_META[status].labelKey)
  const hasExperience = !group.stale && group.experience_label !== 'unknown'
  const experience = GROUP_EXPERIENCE_META[group.experience_label]
  const ExperienceIcon = experience.icon
  const messageKey =
    evidence.source === 'window' && status === group.confidence_status
      ? getGroupStatusMessage(group)
      : ''
  const message = messageKey && t(messageKey)
  const rate = group.cache_stats?.request_hit_rate
  const candy = group.candy_check
  const hasCacheRate =
    group.cache_stats?.status === 'ok' &&
    rate != null &&
    Number.isFinite(rate) &&
    rate > 0

  const requests = useMemo(
    () => describeGroupRequests(group.recent_events, t),
    [group.recent_events, t]
  )
  const successful = requests.filter((item) => item.status === 'success').length
  const successRate =
    evidence.successRate == null ? '—' : formatPercent(evidence.successRate)
  let ratePeriod: string = props.window === 'now' ? '5m' : props.window
  let sampledAt: string | undefined
  if (evidence.source === 'recent') {
    ratePeriod = t('Recent requests ({{total}})', {
      total: evidence.sampleCount,
    })
  } else if (evidence.source === 'last-sample') {
    ratePeriod = `${ratePeriod} · ${t('Last sample')}`
    if (group.sampled_at > 0) {
      sampledAt = beijing(group.sampled_at * 1000)
    }
  }
  const summary = t(
    '{{successful}} successful and {{failed}} failed requests',
    { successful, failed: requests.length - successful }
  )
  const histories: GroupSignalHistory[] = [
    {
      kind: 'requests',
      quality: candy ? undefined : group.quality,
      heading: t('Last 60 requests'),
      summary,
      inspectLabel: t('Inspect individual requests'),
      entries: requests,
      selectedKey: requestKey,
      onSelect: setRequestKey,
    },
  ]
  if (candy) {
    const outcomes = {
      passed: { status: 'success', label: t('Passed') },
      degraded: { status: 'failure', label: t('Clear degradation') },
      suspected: { status: 'suspected', label: t('Suspected degradation') },
      wrong: { status: 'suspected', label: t('Suspected degradation') },
      failed: { status: 'unknown', label: t('Check failed') },
    } as const
    const reasons = {
      calculation: t('Calculation error'),
      format: t('Incorrect answer format'),
    }
    histories.push({
      kind: 'candy',
      quality: group.quality,
      heading: t('Last 60 reasoning checks'),
      summary: `${t('Candy test')} · ${candy.model}`,
      inspectLabel: t('Inspect individual reasoning checks'),
      emptyLabel: candy.unavailable ? t('Unavailable') : undefined,
      entries: candy.recent_events.map((event) => ({
        key: event.probe_id || String(event.ts),
        probeId: event.probe_id,
        answer: event.answer,
        status: outcomes[event.status]?.status ?? 'unknown',
        label: [
          beijing(event.ts * 1000),
          candy.model,
          event.status === 'wrong' && event.reason
            ? (reasons[event.reason] ?? t('Suspected degradation'))
            : (outcomes[event.status]?.label ?? t('Unavailable')),
        ].join(' · '),
      })),
      selectedKey: checkKey,
      onSelect: setCheckKey,
    })
  }

  return (
    <article
      className='gs-card'
      data-status={status}
      aria-labelledby={`${id}-name`}
    >
      <div className='gs-card-main'>
        <header className='gs-card-header'>
          <span className='gs-avatar' aria-hidden='true'>
            {family === 'Other' || family === 'Multiple providers' ? (
              <Layers3 size={15} />
            ) : (
              (monograms[family] ?? family[0])
            )}
          </span>
          <div className='min-w-0 flex-1'>
            <h3 id={`${id}-name`}>{displayName}</h3>
            <p className='truncate' title={description}>
              {description ?? t('User group')}
            </p>
          </div>
          <span className='gs-status-pill' title={message || undefined}>
            {statusLabel}
          </span>
        </header>

        <dl className='gs-card-speed'>
          <div>
            <dt>
              {hasExperience ? (
                <span
                  role='img'
                  aria-label={t(experience.labelKey)}
                  title={t(experience.labelKey)}
                >
                  <ExperienceIcon aria-hidden='true' size={12} />
                </span>
              ) : (
                <Clock3 aria-hidden='true' size={12} />
              )}
              {t('TTFT')}
            </dt>
            <dd>
              {displayDuration(group.stale ? undefined : group.avg_ttft_ms)}
            </dd>
          </div>
          <div>
            <dt>{t('Response Time')}</dt>
            <dd>
              {displayDuration(group.stale ? undefined : group.avg_latency_ms)}
            </dd>
          </div>
        </dl>

        <dl className='gs-card-rates'>
          <div>
            <dt>
              {t('Success rate')}{' '}
              <span className='gs-period' title={sampledAt}>
                {ratePeriod}
              </span>
            </dt>
            <dd className='gs-success-rate'>
              <Percentage value={successRate} />
            </dd>
          </div>
          <div>
            <dt>
              {t('Cache hit rate')} <span className='gs-period'>24h</span>
              <button
                type='button'
                className='gs-cache-help'
                aria-label={t('About the 24-hour request cache hit rate')}
                aria-expanded={showCacheHelp}
                aria-controls={`${id}-cache`}
                onClick={() => setShowCacheHelp(!showCacheHelp)}
              >
                <Info aria-hidden='true' size={12} />
              </button>
            </dt>
            <dd className='gs-cache-rate'>
              <Percentage value={hasCacheRate ? formatPercent(rate) : '—'} />
            </dd>
          </div>
        </dl>
        <p id={`${id}-cache`} className='gs-cache-note' hidden={!showCacheHelp}>
          {!hasCacheRate &&
            `${t('No cache hit rate is available for this period.')} `}
          {t(
            'A request counts as a hit when more than 30% of its input tokens come from cache. Counts successful text requests with reported usage that meet the model’s minimum input length for caching, if known. Non-streaming requests must also have cached input.'
          )}
        </p>
        {histories.map((history) => (
          <GroupSignalBars
            key={history.kind}
            history={history}
            onInspect={() => props.onExpandedChange(true)}
          />
        ))}
      </div>
      <footer className='gs-card-footer'>
        <span>{message}</span>
        <button
          type='button'
          aria-expanded={props.expanded}
          aria-controls={`${id}-details`}
          aria-label={
            props.expanded
              ? t('Hide details for {{group}}', { group: displayName })
              : t('Show details for {{group}}', { group: displayName })
          }
          onClick={() => props.onExpandedChange(!props.expanded)}
        >
          {group.ratio != null && Number.isFinite(group.ratio) && (
            <span className='gs-ratio'>
              {t('Multiplier')} <b>{group.ratio}×</b> ·{' '}
            </span>
          )}
          {props.expanded ? t('Collapse') : t('Details')}{' '}
          <ChevronDown size={12} aria-hidden='true' />
        </button>
      </footer>
      <div
        id={`${id}-details`}
        className='gs-request-details'
        hidden={!props.expanded}
      >
        {props.expanded && (
          <>
            {description && <p>{description}</p>}
            <code>
              <span className='sr-only'>{t('Group identifier')} </span>
              {group.group}
            </code>
            {histories.map((history) => (
              <GroupSignalInspector key={history.kind} history={history} />
            ))}
          </>
        )}
      </div>
    </article>
  )
}

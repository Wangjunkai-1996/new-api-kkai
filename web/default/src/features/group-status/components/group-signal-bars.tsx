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
import { useTranslation } from 'react-i18next'

import {
  GroupQualityBadge,
  ProbeEvidence,
} from '@/features/quality/group-quality'
import type { GroupQuality } from '@/features/quality/schema'

import { GROUP_SIGNAL_COUNT } from '../signal'

const slots = Array.from({ length: GROUP_SIGNAL_COUNT }, (_, slot) => slot)

export type GroupSignalHistory = {
  kind: 'requests' | 'candy'
  quality?: GroupQuality
  heading: string
  summary: string
  inspectLabel: string
  emptyLabel?: string
  entries: {
    probeId?: string
    key: string
    label: string
    answer?: string
    status: 'success' | 'failure' | 'suspected' | 'unknown'
  }[]
  selectedKey?: string
  onSelect: (key: string) => void
}

export function GroupSignalBars(props: {
  history: GroupSignalHistory
  onInspect: () => void
}) {
  const { history } = props
  const { t } = useTranslation()
  return (
    <>
      <div className='gs-trace-heading'>
        <span>{history.heading}</span>
        <GroupQualityBadge
          quality={history.quality}
          checked={history.kind === 'candy'}
        />
        <span>{t('Older → newer')}</span>
      </div>
      {history.entries.length ? (
        <div className='gs-trace' role='img' aria-label={history.summary}>
          {slots.map((slot) => {
            const entry =
              history.entries[
                slot - GROUP_SIGNAL_COUNT + history.entries.length
              ]
            if (!entry) return <i key={slot} aria-hidden='true' />
            // The detail slider is the single keyboard entry for the same events.
            return (
              <button
                type='button'
                key={slot}
                tabIndex={-1}
                title={entry.label}
                data-result={entry.status}
                onClick={() => {
                  history.onSelect(entry.key)
                  props.onInspect()
                }}
              />
            )
          })}
        </div>
      ) : (
        <p className='gs-empty-trace'>
          {history.emptyLabel ?? t('No history data available')}
        </p>
      )}
    </>
  )
}

export function GroupSignalInspector({
  history,
}: {
  history: GroupSignalHistory
}) {
  const { t } = useTranslation()
  const { entries, selectedKey } = history
  const latest = entries.at(-1)
  if (!latest) return null
  const index = entries.findIndex((entry) => entry.key === selectedKey)
  // Do not substitute another probe when the selected item rotates out.
  if (history.kind === 'candy' && selectedKey && index < 0) {
    return (
      <div className='gs-inspector'>
        <span role='status'>{t('Check details unavailable')}</span>
        <button type='button' onClick={() => history.onSelect(latest.key)}>
          {t('Latest')}
        </button>
      </div>
    )
  }
  const selectedIndex = index < 0 ? entries.length - 1 : index
  const selected = entries[selectedIndex]
  return (
    <div className='gs-inspector'>
      <span>{history.summary}</span>
      <input
        type='range'
        aria-label={history.inspectLabel}
        aria-valuetext={selected.label}
        min={0}
        max={entries.length - 1}
        step={1}
        value={selectedIndex}
        onChange={(event) =>
          history.onSelect(entries[event.currentTarget.valueAsNumber].key)
        }
      />
      <output>
        {selected.label}
        {history.kind === 'candy' && selected.status !== 'unknown' && (
          <span className='gs-candy-answer'>
            {selected.answer ? (
              <>
                <span>{t('Original answer')}</span>
                <bdi dir='auto'>{selected.answer}</bdi>
              </>
            ) : (
              <span>{t('No answer was saved for this check.')}</span>
            )}
          </span>
        )}
      </output>
      {history.kind === 'candy' && selected.probeId && (
        <ProbeEvidence id={selected.probeId} />
      )}
    </div>
  )
}

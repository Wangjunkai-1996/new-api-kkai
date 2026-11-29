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

import { getGroupWindowSuccessRate } from './format'
import { getGroupSignalEvents } from './signal'
import type {
  GroupConfidenceStatus,
  GroupStatusEntry,
  GroupStatusWindow,
} from './types'

export type GroupHealthEvidence = {
  status: GroupConfidenceStatus
  source: 'window' | 'recent' | 'last-sample' | 'none'
  successRate: number | null
  sampleCount: number
}

// Mirror kkai_group_status_classify.go for samples without a server verdict.
// Recent request history is count-based, so its thresholds do not change with the selected window.
function classifyObservedRate(
  rate: number,
  count: number,
  window: GroupStatusWindow
): GroupConfidenceStatus {
  const minimumSamples = window === 'now' || window === '15m' ? 8 : 20
  if (count < minimumSamples) {
    if (rate === 100) return 'stable'
    return rate < 50 ? 'unavailable' : 'unstable'
  }
  if (rate >= 99.9) return 'excellent'
  if (rate >= 99) return 'smooth'
  if (rate >= (window === 'now' ? 80 : 95)) return 'stable'
  return rate < (window === 'now' ? 50 : 80) ? 'unavailable' : 'unstable'
}

export function getGroupHealthEvidence(
  group: GroupStatusEntry,
  window: GroupStatusWindow
): GroupHealthEvidence {
  const windowRate = getGroupWindowSuccessRate(group)
  if (
    windowRate !== null &&
    !group.stale &&
    group.confidence_status &&
    group.confidence_status !== 'unknown'
  ) {
    return {
      status: group.confidence_status,
      source: 'window',
      successRate: windowRate,
      sampleCount: group.request_count,
    }
  }

  const events = getGroupSignalEvents(group.recent_events)
  if (events.length) {
    const successes = events.filter(
      (event) => event.status === 'success'
    ).length
    const successRate = (successes / events.length) * 100
    return {
      status: classifyObservedRate(successRate, events.length, 'now'),
      source: 'recent',
      successRate,
      sampleCount: events.length,
    }
  }

  if (windowRate !== null) {
    return {
      status: classifyObservedRate(windowRate, group.request_count, window),
      source: group.stale ? 'last-sample' : 'window',
      successRate: windowRate,
      sampleCount: group.request_count,
    }
  }
  return {
    status: 'unknown',
    source: 'none',
    successRate: null,
    sampleCount: 0,
  }
}

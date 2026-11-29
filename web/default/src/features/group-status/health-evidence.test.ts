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

import { describe, expect, test } from 'vitest'

import { getGroupHealthEvidence } from './health-evidence'
import type { GroupRecentEvent, GroupStatusEntry } from './types'

const idle: GroupStatusEntry = {
  group: 'qa',
  desc: '',
  status: 'unknown',
  confidence: 'low',
  message: '',
  confidence_status: 'unknown',
  experience_label: 'unknown',
  display_message: '',
  request_count: 0,
  success_rate: 0,
  avg_latency_ms: 0,
  avg_ttft_ms: 0,
  updated_at: 0,
  sampled_at: 0,
  stale: false,
  data_source: 'local',
  recent_events: [],
}

function recent(successes: number, failures: number): GroupRecentEvent[] {
  return Array.from({ length: successes + failures }, (_, i) => ({
    ts: i + 1,
    status: i < successes ? 'success' : 'failure',
  }))
}

describe('group directory health evidence', () => {
  test('uses a classified current window when it disagrees with the recent request history', () => {
    const group = {
      ...idle,
      confidence_status: 'unavailable' as const,
      request_count: 4,
      success_rate: 0,
      recent_events: recent(60, 0),
    }
    expect(getGroupHealthEvidence(group, 'now')).toEqual({
      status: 'unavailable',
      source: 'window',
      successRate: 0,
      sampleCount: 4,
    })
  })

  test.each([
    [60, 0, 'excellent', 100],
    [1, 0, 'stable', 100],
    [48, 12, 'stable', 80],
    [30, 30, 'unstable', 50],
    [1, 3, 'unavailable', 25],
    [0, 60, 'unavailable', 0],
  ] as const)(
    'derives a verdict from %i successes and %i failures when no window samples exist',
    (successes, failures, status, successRate) => {
      const group = { ...idle, recent_events: recent(successes, failures) }
      const expected = {
        status,
        source: 'recent',
        successRate,
        sampleCount: successes + failures,
      }
      expect(getGroupHealthEvidence(group, 'now')).toEqual(expected)
      expect(getGroupHealthEvidence(group, '24h')).toEqual(expected)
    }
  )

  test('uses the newest 60 events when the last window sample is stale', () => {
    const group = {
      ...idle,
      stale: true,
      confidence_status: 'stable' as const,
      request_count: 12,
      success_rate: 100,
      recent_events: recent(2, 60).reverse(),
    }
    expect(getGroupHealthEvidence(group, '1h')).toEqual({
      status: 'unavailable',
      source: 'recent',
      successRate: 0,
      sampleCount: 60,
    })
  })

  test('prefers observed requests when the server could not classify its current aggregate', () => {
    const group = {
      ...idle,
      request_count: 1,
      success_rate: 0,
      recent_events: recent(60, 0),
    }
    expect(getGroupHealthEvidence(group, '24h')).toMatchObject({
      status: 'excellent',
      source: 'recent',
      successRate: 100,
    })
  })

  test('uses an available window aggregate when there is no request history', () => {
    const group = { ...idle, request_count: 100, success_rate: 96, stale: true }
    expect(getGroupHealthEvidence(group, '24h')).toEqual({
      status: 'stable',
      source: 'last-sample',
      successRate: 96,
      sampleCount: 100,
    })
    expect(
      getGroupHealthEvidence(
        { ...idle, request_count: 1, success_rate: 0 },
        '24h'
      )
    ).toEqual({
      status: 'unavailable',
      source: 'window',
      successRate: 0,
      sampleCount: 1,
    })
  })

  test('leaves an unsampled group empty even if the wire format carries a default rate', () => {
    expect(getGroupHealthEvidence(idle, 'now')).toEqual({
      status: 'unknown',
      source: 'none',
      successRate: null,
      sampleCount: 0,
    })
    expect(
      getGroupHealthEvidence(
        { ...idle, request_count: 1, success_rate: Number.NaN },
        'now'
      )
    ).toMatchObject({ source: 'none', successRate: null })
  })
})

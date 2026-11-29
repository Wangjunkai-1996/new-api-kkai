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

import { expect, test } from 'vitest'

import { filterGroupDirectory, indexGroupDirectory } from './directory'
import type { GroupStatusEntry } from './types'

const BASE_GROUP: GroupStatusEntry = {
  group: 'base',
  desc: '',
  status: 'operational',
  confidence: 'high',
  message: '',
  confidence_status: 'stable',
  experience_label: 'normal',
  display_message: '',
  request_count: 60,
  success_rate: 100,
  avg_latency_ms: 1000,
  avg_ttft_ms: 500,
  updated_at: 0,
  sampled_at: 0,
  stale: false,
  data_source: 'redis',
  recent_events: [],
}

function createGroup(
  group: string,
  overrides: Partial<GroupStatusEntry> = {}
): GroupStatusEntry {
  return { ...BASE_GROUP, ...overrides, group }
}

test('prioritizes families, ranks by health, and puts all unavailable groups last', () => {
  const groups = [
    createGroup('gemini-offline', {
      confidence_status: 'unavailable',
      success_rate: 0,
    }),
    createGroup('deepseek-live', { confidence_status: 'excellent' }),
    createGroup('claude-live', { confidence_status: 'excellent' }),
    createGroup('deepseek-offline', {
      confidence_status: 'unavailable',
      success_rate: 0,
    }),
    createGroup('gpt-stable'),
    createGroup('auto', {
      display_name: 'GPT',
      confidence_status: 'excellent',
    }),
    createGroup('gemini-empty', {
      request_count: 0,
      confidence_status: 'unknown',
    }),
    createGroup('gpt-unstable', { confidence_status: 'unstable' }),
    createGroup('claude-offline', {
      confidence_status: 'unavailable',
      success_rate: 0,
    }),
    createGroup('gpt-offline', {
      confidence_status: 'unavailable',
      success_rate: 0,
    }),
    createGroup('vendor-empty', {
      request_count: 0,
      confidence_status: 'unknown',
    }),
    createGroup('claude-live-2', {
      confidence_status: 'unknown',
      request_count: 0,
      recent_events: Array.from({ length: 60 }, (_, ts) => ({
        ts,
        status: 'success',
      })),
    }),
  ]
  const initialOrder = groups.map((g) => g.group)
  const directory = indexGroupDirectory(groups, 'now')
  expect(directory.rows.map((r) => r.group.group)).toEqual([
    'claude-live',
    'claude-live-2',
    'gpt-stable',
    'gpt-unstable',
    'gemini-empty',
    'deepseek-live',
    'auto',
    'vendor-empty',
    'gpt-offline',
    'claude-offline',
    'gemini-offline',
    'deepseek-offline',
  ])
  expect(directory.counts).toEqual({
    all: 12,
    healthy: 5,
    attention: 5,
    unknown: 2,
  })
  expect(
    filterGroupDirectory(directory, 'ＬＩＶＥ', 'healthy', 'Claude').map(
      (r) => r.group.group
    )
  ).toEqual(['claude-live', 'claude-live-2'])
  expect(groups.map((g) => g.group)).toEqual(initialOrder)
})

test('breaks health ties by GPT, Claude, Gemini, then natural display name and key', () => {
  const groups = [
    createGroup('gemini-x'),
    createGroup('claude-x'),
    createGroup('gpt-z', {
      display_name: 'GPT 2',
      success_rate: 94,
      sampled_at: 10,
    }),
    createGroup('gpt-c', {
      display_name: 'GPT 10',
      success_rate: 97,
      sampled_at: 12,
    }),
    createGroup('gpt-a', {
      display_name: 'GPT 2',
      success_rate: 96,
      sampled_at: 11,
    }),
  ]
  expect(
    indexGroupDirectory(groups, 'now').rows.map((r) => r.group.group)
  ).toEqual(['gpt-a', 'gpt-z', 'gpt-c', 'claude-x', 'gemini-x'])
})

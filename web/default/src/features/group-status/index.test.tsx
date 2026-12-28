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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { GroupStatusPage } from '.'
import { groupStatusQueryOptions } from './api'
import type { GroupStatusResult } from './types'

function snapshot(size: number): GroupStatusResult {
  return {
    generated_at: 1,
    window: 'now',
    window_minutes: 5,
    window_hours: 0,
    data_source: 'redis',
    redis_available: true,
    groups: Array.from({ length: size }, (_, index) => ({
      group: index === 12 ? 'claude-cursor' : `gpt-${index}`,
      desc: 'Enterprise pool',
      confidence_status: index === 12 ? 'unstable' : 'stable',
      status: 'operational',
      confidence: 'high',
      message: '',
      experience_label: 'smooth',
      display_message: '',
      request_count: 8,
      success_rate: 100,
      avg_latency_ms: 850,
      avg_ttft_ms: 200,
      updated_at: 1,
      sampled_at: 1,
      stale: index === 0,
      data_source: 'redis',
      recent_events: null,
    })),
  }
}

test('shows every match in one list, preserves full summary counts and retains data on a failed refresh', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const key = groupStatusQueryOptions('now').queryKey
  const data = snapshot(29)
  client.setQueryData(key, data)
  const request = vi.spyOn(api, 'get').mockRejectedValue(new Error('offline'))
  const view = render(
    <QueryClientProvider client={client}>
      <GroupStatusPage />
    </QueryClientProvider>
  )
  expect(
    screen.getByRole('heading', { level: 1, name: /My groups/ })
  ).toBeInTheDocument()
  expect(screen.getAllByRole('article')).toHaveLength(29)
  expect(
    screen.queryByRole('button', { name: 'Next page' })
  ).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: /Needs attention/ }))
  fireEvent.change(
    screen.getByRole('combobox', { name: 'Filter by model family' }),
    { target: { value: 'Claude' } }
  )
  const input = screen.getByRole('textbox', {
    name: 'Search group names, IDs or descriptions',
  })
  fireEvent.change(input, {
    target: { value: 'ＥＮＴＥＲＰＲＩＳＥ  ＣＵＲＳＯＲ' },
  })
  expect(screen.getAllByRole('article')).toHaveLength(1)
  expect(
    screen.getByRole('button', { name: /Visible groups/ })
  ).toHaveTextContent('29')
  fireEvent.change(input, { target: { value: 'missing' } })
  expect(screen.getByText('No matching groups')).toBeVisible()
  fireEvent.click(screen.getAllByRole('button', { name: 'Reset filters' })[0])
  expect(input).toHaveFocus()
  expect(screen.getAllByRole('article')).toHaveLength(29)
  expect(request).not.toHaveBeenCalled()
  act(() => {
    client.setQueryData(key, snapshot(20))
  })
  await waitFor(() => expect(screen.getAllByRole('article')).toHaveLength(20))
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  const alert = await screen.findByRole('alert')
  expect(
    within(alert).getByText(
      'Refresh failed. Showing the latest available data.'
    )
  ).toBeVisible()
  expect(screen.getAllByRole('article')).toHaveLength(20)
  view.unmount()
  client.clear()
})

test('coverage intersects other filters, includes closing, and never infers eligibility from health', () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const data = snapshot(7)
  const modes = ['covered', 'closing', 'off', 'off', 'covered', 'closing'] as const
  modes.forEach((mode, index) => {
    data.groups[index].quality = {
      group_uid: String(index),
      effective_at_ms: 1,
      policy_version: '1',
      mode,
      evidence_state: 'review',
      coverage_blocked: index >= 3,
    }
  })
  client.setQueryData(groupStatusQueryOptions('now').queryKey, data)
  const view = render(
    <QueryClientProvider client={client}>
      <GroupStatusPage />
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: /GPT protection/ }))
  expect(screen.getAllByRole('article')).toHaveLength(2)
  expect(screen.getByText('Full GPT refund')).toBeVisible()
  expect(screen.getByText('GPT covered until recovery')).toBeVisible()
  fireEvent.change(
    screen.getByRole('textbox', {
      name: 'Search group names, IDs or descriptions',
    }),
    { target: { value: 'gpt-2' } }
  )
  expect(screen.getByText('No matching groups')).toBeVisible()
  fireEvent.click(screen.getAllByRole('button', { name: 'Reset filters' })[0])
  expect(screen.getAllByRole('article')).toHaveLength(7)
  expect(screen.getAllByText('Coverage under review')).toHaveLength(3)
  view.unmount()
  client.clear()
})

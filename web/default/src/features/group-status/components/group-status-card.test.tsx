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

import { fireEvent, render, screen } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, test } from 'vitest'

import { indexGroupDirectory } from '../directory'
import type { GroupStatusEntry } from '../types'
import { GroupStatusCard } from './group-status-card'

const BASE_GROUP: GroupStatusEntry = {
  group: 'test-group',
  desc: 'Test group',
  status: 'operational',
  confidence: 'high',
  message: 'Group status message: stable',
  confidence_status: 'stable',
  experience_label: 'normal',
  display_message: 'Group status message: stable',
  request_count: 20,
  success_rate: 100,
  avg_latency_ms: 800,
  avg_ttft_ms: 300,
  updated_at: 1,
  sampled_at: 1,
  stale: false,
  data_source: 'redis',
  recent_events: [],
}

function CardFixture(props: { group: GroupStatusEntry }) {
  const [expanded, setExpanded] = useState(false)
  return (
    <GroupStatusCard
      row={indexGroupDirectory([props.group], '1h').rows[0]}
      window='1h'
      expanded={expanded}
      onExpandedChange={setExpanded}
    />
  )
}

describe('group status card', () => {
  test('shows a second history bar and flags the first wrong answer immediately', () => {
    const { rerender } = render(
      <CardFixture
        group={{
          ...BASE_GROUP,
          recent_events: [{ ts: 10, status: 'success' }],
          candy_check: {
            model: 'gpt-5',
            recent_events: [
              { ts: 300, status: 'passed' },
              { ts: 600, status: 'failed' },
              { ts: 900, status: 'suspected' },
              { ts: 1200, status: 'degraded' },
            ],
          },
        }}
      />
    )
    const trace = screen.getByRole('img', { name: 'Candy test · gpt-5' })
    expect(trace.children).toHaveLength(60)
    const [passed, unknown, suspected, degraded] = [
      ...trace.querySelectorAll('button'),
    ]
    expect(passed).toHaveAttribute('data-result', 'success')
    expect(unknown).toHaveAttribute('data-result', 'unknown')
    expect(suspected).toHaveAttribute('data-result', 'suspected')
    expect(suspected.title).toContain('Suspected degradation')
    expect(degraded).toHaveAttribute('data-result', 'failure')
    expect(degraded).toBe(trace.lastElementChild)
    expect(degraded.title).toContain('Clear degradation')
    fireEvent.click(suspected)
    expect(
      screen.getByText('No answer was saved for this check.')
    ).toBeVisible()
    expect(screen.getByText('Last 60 requests')).toBeVisible()
    expect(screen.getByText('Last 60 reasoning checks')).toBeVisible()
    expect(screen.getByText('Stable')).toBeVisible()
    expect(screen.getAllByText('%')).toHaveLength(1)
    fireEvent.click(unknown)
    const slider = screen.getByRole('slider', {
      name: 'Inspect individual reasoning checks',
    })
    expect(slider).toHaveAttribute('aria-valuetext', unknown.title)
    fireEvent.change(slider, { target: { value: '3' } })
    expect(slider).toHaveAttribute('aria-valuetext', degraded.title)
    expect(
      screen.getByRole('slider', { name: 'Inspect individual requests' })
    ).toHaveAttribute('aria-valuetext', expect.stringContaining('Success'))
    rerender(<CardFixture group={BASE_GROUP} />)
    expect(
      screen.queryByText('Last 60 reasoning checks')
    ).not.toBeInTheDocument()
  })

  test('shows the selected original answer and reason as plain text', () => {
    const original = '  <b>不确定</b>\n个  '
    render(
      <CardFixture
        group={{
          ...BASE_GROUP,
          candy_check: {
            model: 'gpt-5',
            recent_events: [
              { ts: 300, status: 'wrong', reason: 'format', answer: original },
              { ts: 600, status: 'wrong', reason: 'calculation', answer: '20' },
              { ts: 900, status: 'failed' },
            ],
          },
        }}
      />
    )
    fireEvent.click(screen.getByTitle(/Incorrect answer format/))
    expect(screen.getByText(/Incorrect answer format/)).toBeVisible()
    const reply = screen.getByText(/<b>不确定/)
    expect(reply.textContent).toBe(original)
    fireEvent.click(screen.getByTitle(/Calculation error/))
    expect(screen.getByText(/Calculation error/)).toBeVisible()
    expect(screen.getByText('20')).toBeVisible()
    expect(screen.queryByText(/<b>不确定/)).not.toBeInTheDocument()
    fireEvent.click(screen.getByTitle(/Check failed/))
    expect(screen.queryByText('Original answer')).not.toBeInTheDocument()
  })

  test('shows the configured name, full description and canonical key in details', () => {
    render(
      <CardFixture
        group={{
          ...BASE_GROUP,
          display_name: 'Customer plan',
          desc: 'Low-cost model pool',
        }}
      />
    )
    expect(screen.getByRole('heading', { name: 'Customer plan' })).toBeVisible()
    expect(screen.getByText('Low-cost model pool')).toBeVisible()
    expect(screen.queryByText('test-group')).not.toBeInTheDocument()
    expect(screen.queryByText('Multiplier')).not.toBeInTheDocument()
    const details = screen.getByRole('button', {
      name: 'Show details for Customer plan',
    })
    details.focus()
    fireEvent.click(details)
    expect(screen.getByText('test-group')).toBeVisible()
    fireEvent.click(details)
    expect(screen.queryByText('test-group')).not.toBeInTheDocument()
    expect(details).toHaveFocus()
  })

  test('preserves a zero multiplier and zero success rate with observed traffic', () => {
    render(
      <CardFixture
        group={{
          ...BASE_GROUP,
          ratio: 0,
          success_rate: 0,
          recent_events: [{ ts: 1, status: 'success' }],
        }}
      />
    )
    expect(screen.getByText('0×')).toBeVisible()
    expect(screen.getByText('Success rate').closest('div')).toHaveTextContent(
      '1h0%'
    )
  })

  test.each([
    { status: 'empty' as const, request_hit_rate: 87 },
    { status: 'unavailable' as const, request_hit_rate: 87 },
    { status: 'ok' as const, request_hit_rate: 0 },
    { status: 'ok' as const, request_hit_rate: null },
    undefined,
  ])('keeps the 24-hour cache row and explains missing data: %o', (cache) => {
    render(
      <CardFixture
        group={{
          ...BASE_GROUP,
          cache_stats: cache && { sample_count: 0, ...cache },
        }}
      />
    )
    expect(screen.getByText('Cache hit rate').closest('div')).toHaveTextContent(
      '24h—'
    )
    const help = screen.getByRole('button', {
      name: 'About the 24-hour request cache hit rate',
    })
    fireEvent.click(help)
    expect(help).toHaveAttribute('aria-expanded', 'true')
    expect(
      screen.getByText(
        /No cache hit rate is available for this period.+more than 30%/
      )
    ).toBeVisible()
    expect(
      screen.getByRole('button', { name: /Show details/ })
    ).toHaveAttribute('aria-expanded', 'false')
  })

  test('keeps independent cache and individual request history when health is stale', () => {
    const group: GroupStatusEntry = {
      ...BASE_GROUP,
      stale: true,
      display_message: 'Data stale',
      cache_stats: { status: 'ok', sample_count: 10, request_hit_rate: 92.84 },
      recent_events: [
        { ts: 60, status: 'success', latency_ms: 3000 },
        { ts: 59, status: 'failure', latency_ms: 450 },
      ],
    }
    const view = render(<CardFixture group={group} />)
    expect(screen.getByText('Unstable')).toBeVisible()
    expect(
      screen.queryByRole('img', { name: 'Unknown' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Data stale')).not.toBeInTheDocument()
    expect(screen.queryByText('300ms')).not.toBeInTheDocument()
    expect(screen.getByText('Success rate').closest('div')).toHaveTextContent(
      'Recent requests (2)50%'
    )
    expect(screen.getByText('Cache hit rate').closest('div')).toHaveTextContent(
      '24h92.84%'
    )

    const failed = screen.getByTitle(/Failure · TTFT: — · Response Time: 450ms/)
    fireEvent.click(failed)
    const slider = screen.getByRole('slider', {
      name: 'Inspect individual requests',
    })
    expect(slider).toHaveAttribute('aria-valuetext', failed.title)
    expect(screen.getByText('1 successful and 1 failed requests')).toBeVisible()
    fireEvent.change(slider, { target: { value: '1' } })
    expect(slider).toHaveAttribute(
      'aria-valuetext',
      expect.stringContaining('Success · TTFT: — · Response Time: 3s')
    )
    view.rerender(
      <CardFixture
        group={{
          ...group,
          recent_events: [
            { ts: 61, status: 'failure' },
            ...(group.recent_events ?? []),
          ],
        }}
      />
    )
    expect(slider).toHaveValue('1')
    expect(slider).toHaveAttribute(
      'aria-valuetext',
      expect.stringContaining('Success')
    )
  })

  test.each([
    { statuses: ['failure'], expected: '0%', health: 'Unavailable' },
    { statuses: ['success'], expected: '100%', health: 'Stable' },
    {
      statuses: ['failure', 'success', 'success'],
      expected: '66.67%',
      health: 'Unstable',
    },
  ] as const)(
    'uses the available history when the window has no samples: $expected',
    ({ statuses, expected, health }) => {
      render(
        <CardFixture
          group={{
            ...BASE_GROUP,
            confidence_status: 'unknown',
            request_count: 0,
            success_rate: 0,
            recent_events: statuses.map((status, index) => ({
              ts: index + 1,
              status,
            })),
          }}
        />
      )
      expect(screen.getByText(health)).toBeVisible()
      expect(
        screen.queryByText('Group status message: stable')
      ).not.toBeInTheDocument()
      expect(screen.getByText('Success rate').closest('div')).toHaveTextContent(
        `Recent requests (${statuses.length})${expected}`
      )
    }
  )

  test('shows no history and no fabricated zero success rate for an unsampled group', () => {
    render(
      <CardFixture
        group={{ ...BASE_GROUP, request_count: 0, recent_events: null }}
      />
    )
    expect(screen.getByText('Success rate').closest('div')).toHaveTextContent(
      '1h—'
    )
    expect(screen.getByText('No requests yet')).toBeVisible()
    expect(screen.getByText('No history data available')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: /Show details/ }))
    expect(screen.queryByRole('slider')).not.toBeInTheDocument()
  })
})

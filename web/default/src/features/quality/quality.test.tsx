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
import { render, screen, waitFor, fireEvent } from '@testing-library/react'
import { describe, test, expect, vi, afterEach } from 'vitest'

import { isPlatformHome } from '@/features/home/hooks/use-quality-promotion'
import { api } from '@/lib/api'

import { amount, beijing } from './format'
import { ChargeDetail, StatementSummary } from './receipt-detail'
import { qualitySearch } from './schema'

vi.mock('@/features/requests/use-request-availability', () => ({
  useRequestAvailability: () => ({ available: false }),
}))
afterEach(() => {
  vi.restoreAllMocks()
})

describe('homepage promotion boundary', () => {
  test('accepts only the platform static page, including its relative form', () => {
    const home = '/assets/kikai-home.html'
    expect(isPlatformHome(home)).toBe(true)
    expect(isPlatformHome(`${location.origin + home}?v=3`)).toBe(true)
    for (const value of [
      null,
      '',
      `${home}/`,
      `//others.example${home}`,
      `https://others.example${home}`,
      'javascript:void(0)',
      `${home}.html`,
    ]) {
      expect(isPlatformHome(value)).toBe(false)
    }
  })
})

describe('individual receipts', () => {
  test('preserves identifiers, rejects invalid search parameters and formats UTC milliseconds', () => {
    expect(
      qualitySearch.parse({
        charge_id: 'c_2',
        statement_id: 'st-1',
        quality_day: '2026-02-29',
        quality_page: -1,
      })
    ).toEqual({ charge_id: 'c_2', statement_id: 'st-1' })
    expect(
      qualitySearch.parse({ charge_id: '../admin', quality: 'covered' })
    ).toEqual({})
    expect(beijing(1798250700000)).toBe('2026-12-26 10:05:00')
    expect(amount('9007199254740993', '?')).toBe('9007199254740993 quota')
    expect(amount(null, '?')).toBe('?')
    expect(amount(550000, '?')).toMatch(/1\.10/)
    expect(amount(1, '?')).toMatch(/0\.000002/)
  })
  test('shows the server aggregate once with destination breakdown', () => {
    render(
      <StatementSummary
        item={{
          day: '2026-12-26',
          statement_id: 'st_1',
          state: 'credited',
          refunded_quota: '1640000',
          pending_quota: '0',
          review_count: 0,
          credited_count: 3,
          revision: '2',
          destinations: { membership: '1250000', wallet: '390000' },
        }}
      />
    )
    expect(screen.getByText('+$3.28')).toBeVisible()
    expect(screen.getByText('$2.50')).toBeVisible()
    expect(screen.getByText('$0.78')).toBeVisible()
  })
  test('pending does not reduce net cost, and only an explicit expansion loads visible evidence', async () => {
    const client = new QueryClient()
    const get = vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        success: true,
        data: {
          model: 'GPT-5.5',
          rule_version: 'v1',
          checked_at_ms: 1798250700000,
          status: 'degraded',
          answer: '<b>29</b>',
        },
      },
    })
    const view = render(
      <QueryClientProvider client={client}>
        <ChargeDetail
          onStatement={vi.fn()}
          item={{
            charge_id: 'c2',
            request_id: 'demo-2',
            model: 'GPT-5.4',
            source: 'membership',
            sent_at_ms: 1798250700000,
            state: 'pending',
            charged_quota: 550000,
            other_refunded_quota: 0,
            refunded_quota: 0,
            pending_quota: 550000,
            net_quota: 550000,
            key_restored_quota: 0,
            event: {
              start_at_ms: 1798250700000,
              end_at_ms: 1798251300000,
              start_probe_id: 'p3',
              end_probe_id: 'p5',
              evidence_state: 'ok',
            },
          }}
        />
      </QueryClientProvider>
    )
    expect(screen.getByText('Net cost').nextElementSibling).toHaveTextContent(
      '$1.10'
    )
    expect(get).not.toHaveBeenCalled()
    fireEvent.click(screen.getByText('Review the original checks'))
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
    expect(get.mock.calls.map(([path]) => path)).toEqual([
      '/api/quality/self/probes/p3',
      '/api/quality/self/probes/p5',
    ])
    await waitFor(() =>
      expect(screen.getAllByText('<b>29</b>')).toHaveLength(2)
    )
    expect(screen.queryByText('29')).not.toBeInTheDocument()
    view.unmount()
    client.clear()
  })
})

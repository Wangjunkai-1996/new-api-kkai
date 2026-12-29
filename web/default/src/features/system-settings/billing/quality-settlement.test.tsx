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
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, afterEach, expect, test, vi } from 'vitest'

import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import { QualitySettlement } from './quality-settlement'

const feature = vi.hoisted(() => ({ enabled: true }))
vi.mock('@/features/quality/hooks', () => ({
  useMainAccount: () => feature.enabled,
}))
const http = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn(), post: vi.fn() }))
vi.mock('@/lib/api', () => ({ api: http }))
vi.mock('@/lib/handle-server-error', () => ({ handleServerError: vi.fn() }))
vi.mock('@/features/quality/format', () => ({
  amount: String,
  beijing: () => '2026-12-13 12:00:00',
}))
const group = {
  group_uid: 'g',
  group_key: 'vip',
  mode: 'off',
  policy_version: '23',
  covered_models: ['gpt-5'],
}
const sim = {
  id: 'sim',
  state: 'verified',
  day: '2026-12-12',
  group_uid: 'g',
  count: 9,
  matched: 0,
  verified_count: 2,
  replay_quota: '42',
  review_count: 0,
  policy_version: '23',
  version: '3',
  pending_quota: '0',
}
const client = new QueryClient()
const success = (data: unknown) => ({ data: { success: true, data } })
function show() {
  render(
    <QueryClientProvider client={client}>
      <QualitySettlement />
    </QueryClientProvider>
  )
}
let reviewFields: Record<string, unknown>
beforeEach(() => {
  reviewFields = {}
  vi.resetAllMocks()
  feature.enabled = true
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 100 })
  http.get.mockImplementation(async (url: string) => {
    if (url.endsWith('/settings')) {
      return success({
        version: '4',
        settlement_time: '01:00',
        paused: false,
        promotion_enabled: false,
      })
    }
    if (url.endsWith('/groups')) return success({ items: [group] })
    if (url.endsWith('/reviews')) {
      return success({
        items: [
          {
            id: 'rv',
            version: '7',
            group_uid: 'g',
            state: 'open',
            start_at_ms: 300,
            end_at_ms: 400,
            reason: 'gap',
            ...reviewFields,
          },
        ],
      })
    }
    return success({ items: [sim] })
  })
})
afterEach(() => {
  client.clear()
  useAuthStore.getState().auth.setUser(null)
})

test('no administrative actions on an unavailable server', async () => {
  http.get.mockRejectedValue(new Error('offline'))
  show()
  expect(await screen.findByText('Unavailable')).toBeVisible()
  expect(screen.queryByText('Run simulation')).toBeNull()
})
test('only a verified simulation of the current group version can enable coverage', async () => {
  show()
  fireEvent.click(
    await screen.findByRole('button', { name: 'Enable coverage' })
  )
  const field = await screen.findByRole('textbox', { name: 'Reason' })
  fireEvent.change(field, { target: { value: 'test approval' } })
  http.put
    .mockRejectedValueOnce(new Error('timeout'))
    .mockResolvedValueOnce(success({}))
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  expect(await screen.findByRole('alert')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(http.put).toHaveBeenCalledTimes(2))
  const [path, body, config] = http.put.mock.calls[0]
  expect(path).toBe('/api/admin/quality/groups/g')
  expect(body).toEqual({
    action: 'enable',
    reason: 'test approval',
    expected_version: '23',
    simulation_id: 'sim',
  })
  expect(config.headers['Idempotency-Key']).toBeTruthy()
  expect(http.put.mock.calls[1]).toEqual(http.put.mock.calls[0])
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})
test('interval decisions require evidence and cannot directly enter a refund amount', async () => {
  show()
  fireEvent.click(await screen.findByRole('button', { name: 'Review queue' }))
  fireEvent.click(
    await screen.findByRole('button', { name: 'Review evidence' })
  )
  fireEvent.change(await screen.findByLabelText('Reason'), {
    target: { value: 'new evidence' },
  })
  fireEvent.change(screen.getByLabelText('Evidence reference'), {
    target: { value: 'probe-1' },
  })
  fireEvent.change(screen.getByLabelText('Decision'), {
    target: { value: 'confirm_excluded' },
  })
  http.post.mockResolvedValue(success({}))
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(http.post).toHaveBeenCalledOnce())
  expect(http.post.mock.calls[0][1]).toEqual({
    action: 'confirm_excluded',
    expected_version: '7',
    evidence: 'probe-1',
    reason: 'new evidence',
  })
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})

test.each([
  'missing_dispatch',
  'ambiguous_dispatch',
  'missing_response_id',
  'async_reset',
  'model_unresolved',
])('only rechecks stored evidence for %s', async (reason) => {
  reviewFields = {
    reason,
    ...(reason === 'model_unresolved'
      ? {}
      : { charge_id: 'debit', request_id: 'source-request' }),
    start_at_ms: reason === 'missing_dispatch' ? 0 : 300,
    end_at_ms: 0,
    settled_at_ms: Date.parse('2026-01-02T00:00:00Z'),
  }
  show()
  fireEvent.click(await screen.findByRole('button', { name: 'Review queue' }))
  fireEvent.click(
    await screen.findByRole('button', { name: 'Review evidence' })
  )
  expect(await screen.findByLabelText('Decision')).toHaveValue('recheck')
  expect(screen.queryByRole('option', { name: 'Confirm eligible' })).toBeNull()
  fireEvent.change(screen.getByLabelText('Reason'), {
    target: { value: 'checked' },
  })
  fireEvent.change(screen.getByLabelText('Evidence reference'), {
    target: { value: 'record' },
  })
  expect(screen.queryByLabelText('Verified dispatch time (Beijing)')).toBeNull()
  expect(screen.queryByRole('checkbox')).toBeNull()
  http.post.mockResolvedValue(success({}))
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(http.post).toHaveBeenCalledOnce())
  expect(http.post.mock.calls[0][0]).toBe(
    '/api/admin/quality/reviews/rv/resolve'
  )
  expect(http.post.mock.calls[0][1]).toEqual({
    action: 'recheck',
    expected_version: '7',
    evidence: 'record',
    reason: 'checked',
  })
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})

test('no calls when quality is disabled', () => {
  feature.enabled = false
  show()
  expect(http.get).not.toHaveBeenCalled()
  expect(screen.queryByText('Run simulation')).toBeNull()
})
test('zero actual matches with verified charges are replayed separately', async () => {
  show()
  expect(await screen.findByText(/If all verified charges/)).toHaveTextContent(
    '42'
  )
  expect(screen.getByText(/Matched/)).toHaveTextContent('0/9')
  expect(screen.getByRole('button', { name: 'Enable coverage' })).toBeEnabled()
})
test('a billing coverage gap blocks enabling a verified simulation', async () => {
  const read = http.get.getMockImplementation()
  http.get.mockImplementation(async (url: string) =>
    url.endsWith('/groups')
      ? success({ items: [{ ...group, coverage_blocked: true }] })
      : read?.(url)
  )
  show()
  expect(
    await screen.findByRole('button', { name: 'Enable coverage' })
  ).toBeDisabled()
})

test('an outdated simulation cannot enable coverage', async () => {
  const read = http.get.getMockImplementation()
  http.get.mockImplementation(async (url: string) =>
    url.endsWith('/simulations')
      ? success({ items: [{ ...sim, policy_version: '22' }] })
      : read?.(url)
  )
  show()
  expect(
    await screen.findByRole('button', { name: 'Enable coverage' })
  ).toBeDisabled()
})

test('matched estimates cannot substitute for missing verification evidence', async () => {
  const read = http.get.getMockImplementation()
  http.get.mockImplementation(async (url: string) =>
    url.endsWith('/simulations')
      ? success({ items: [{ ...sim, matched: 1, verified_count: undefined }] })
      : read?.(url)
  )
  show()
  expect(
    await screen.findByRole('button', { name: 'Enable coverage' })
  ).toBeDisabled()
})

test('a delayed write error is scoped to the originating administrator', async () => {
  let reject!: (error: Error) => void
  http.put.mockImplementationOnce(
    () =>
      new Promise((_, fail) => {
        reject = fail
      })
  )
  show()
  fireEvent.click(
    await screen.findByRole('button', { name: 'Enable coverage' })
  )
  fireEvent.change(await screen.findByLabelText('Reason'), {
    target: { value: 'first user' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(http.put).toHaveBeenCalledOnce())
  act(() => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'admin2', role: 100 })
  })
  await screen.findByRole('button', { name: 'Enable coverage' })
  expect(screen.queryByRole('dialog')).toBeNull()
  const reads = http.get.mock.calls.length
  await act(async () => {
    reject(new Error('first user'))
  })
  expect(handleServerError).not.toHaveBeenCalled()
  expect(http.get).toHaveBeenCalledTimes(reads)
})

test('first activation interval is server selected and never sends timestamps', async () => {
  const get = http.get.getMockImplementation()
  http.get.mockImplementation(async (url: string) =>
    url.endsWith('/groups')
      ? success({
          items: [
            { ...group, policy_version: '1', supports_initial_window: true },
          ],
        })
      : get?.(url)
  )
  show()
  fireEvent.change(await screen.findByRole('combobox'), {
    target: { value: 'g' },
  })
  fireEvent.click(
    await screen.findByRole('button', { name: 'Test a settled interval' })
  )
  expect(screen.queryByLabelText('Usage date')).toBeNull()
  fireEvent.change(await screen.findByLabelText('Reason'), {
    target: { value: 'check today' },
  })
  http.post.mockResolvedValue(success({}))
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(http.post).toHaveBeenCalledOnce())
  expect(http.post.mock.calls[0][1]).toEqual({
    reason: 'check today',
    expected_version: '1',
    group_uid: 'g',
    day: '2026-12-13',
    initial_window: true,
  })
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})

test('window approval shows the trial bounds and requires explicit scope', async () => {
  const get = http.get.getMockImplementation()
  http.get.mockImplementation(async (url: string) =>
    url.endsWith('/simulations')
      ? success({
          items: [
            { ...sim, id: 'w_trial', window: { start_ms: 1000, end_ms: 2000 } },
          ],
        })
      : get?.(url)
  )
  show()
  expect(await screen.findByText(/Trial interval/)).toBeVisible()
  fireEvent.click(
    await screen.findByRole('button', { name: 'Enable coverage' })
  )
  expect(
    await screen.findByText(/Earlier usage will not be refunded/)
  ).toBeVisible()
  fireEvent.change(await screen.findByLabelText('Reason'), {
    target: { value: 'test approval' },
  })
  http.put.mockResolvedValue(success({}))
  fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
  await waitFor(() => expect(http.put).toHaveBeenCalledOnce())
  expect(http.put.mock.calls[0][1]).toEqual({
    action: 'enable',
    reason: 'test approval',
    expected_version: '23',
    simulation_id: 'w_trial',
    initial_window: true,
  })
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})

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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, expect, test, vi } from 'vitest'

import { GroupCandySettings } from './group-candy-settings'

const save = vi.hoisted(() => vi.fn())
vi.mock('../hooks/use-update-option', () => ({
  useUpdateOption: () => ({ mutate: save, isPending: false }),
}))
vi.mock('../api', () => ({
  getGroupCandyCatalog: async () => ({
    success: true,
    data: { basic: ['gpt-5'], premium: ['gpt-5', 'gpt-5.1'] },
  }),
}))

beforeEach(() => {
  save.mockClear()
})

function renderSettings(models: string) {
  const client = new QueryClient()
  render(
    <QueryClientProvider client={client}>
      <GroupCandySettings models={models} />
    </QueryClientProvider>
  )
  return client
}

test('hides the controls when an older backend omits the option', () => {
  const client = renderSettings('')
  expect(screen.queryByText('GPT reasoning checks')).not.toBeInTheDocument()
  client.clear()
})

test('allows turning off the last check after its group is removed', async () => {
  const client = renderSettings('{"retired":"gpt-5"}')
  fireEvent.click(screen.getByText('GPT reasoning checks'))
  const retired = await screen.findByRole('combobox', { name: 'retired' })
  expect(retired).toHaveValue('gpt-5')
  expect(
    screen.getByRole('option', { name: 'gpt-5 · Unavailable' })
  ).toBeDisabled()
  fireEvent.change(retired, { target: { value: '' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save checks' }))
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith({ key: 'GroupCandyModels', value: '{}' })
  )
  client.clear()
})

test('enables and disables the scheduled check only for the selected groups', async () => {
  const client = renderSettings('{"basic":"gpt-5"}')
  fireEvent.click(screen.getByText('GPT reasoning checks'))
  const basic = await screen.findByRole('combobox', { name: 'basic' })
  const premium = screen.getByRole('combobox', { name: 'premium' })
  expect(basic).toHaveValue('gpt-5')
  expect(premium).toHaveValue('')
  fireEvent.change(basic, { target: { value: '' } })
  fireEvent.change(premium, { target: { value: 'gpt-5.1' } })
  expect(save).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Save checks' }))
  await waitFor(() =>
    expect(save).toHaveBeenCalledWith({
      key: 'GroupCandyModels',
      value: '{"premium":"gpt-5.1"}',
    })
  )
  client.clear()
})

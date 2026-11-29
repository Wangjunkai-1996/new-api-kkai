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

import { render, screen } from '@testing-library/react'
import { expect, test } from 'vitest'

import type { GroupStatusResult } from '../types'
import { GroupStatusSummary } from './group-status-summary'

const result: GroupStatusResult = {
  generated_at: 1747000000,
  window: 'now',
  window_minutes: 5,
  window_hours: 0,
  data_source: 'redis+local',
  redis_available: true,
  groups: [],
}
const counts = { all: 4, healthy: 2, attention: 1, unknown: 1 }

test.each([
  [counts, 'Groups needing attention: 1'],
  [{ ...counts, healthy: 3, attention: 0 }, 'Groups are healthy'],
  [{ all: 4, healthy: 0, attention: 0, unknown: 4 }, 'Group status unknown'],
  [{ all: 0, healthy: 0, attention: 0, unknown: 0 }, 'Group health overview'],
])('summarizes visible groups from the current window', (counts, label) => {
  render(<GroupStatusSummary result={result} counts={counts} isError={false} />)
  expect(screen.getByText(label)).toBeInTheDocument()
})

test.each([
  ['none', false, 'Awaiting traffic'],
  ['local', false, 'Fallback mode · local sampling'],
  ['database+local', false, 'Fallback mode · local sampling'],
  ['database+redis+local', true, 'Database + live sampling'],
  ['redis+local', true, 'Live sampling'],
])(
  'reflects the source and its precedence for %s',
  (source, available, label) => {
    render(
      <GroupStatusSummary
        result={{ ...result, data_source: source, redis_available: available }}
        counts={counts}
        isError
      />
    )
    expect(screen.getByText(label)).toHaveAttribute('title', source)
    expect(screen.getByText(/^Updated /)).toBeInTheDocument()
  }
)

test('shows the first load failure without a synthetic update time', () => {
  render(
    <GroupStatusSummary
      counts={{ all: 0, healthy: 0, attention: 0, unknown: 0 }}
      isError
    />
  )
  expect(screen.getByText('Loading failed')).toBeInTheDocument()
  expect(screen.queryByText(/^Updated /)).not.toBeInTheDocument()
})

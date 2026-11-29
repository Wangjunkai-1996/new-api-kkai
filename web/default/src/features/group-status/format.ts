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

import { formatNumber, formatPercent } from '@/lib/format'

import type { GroupStatusEntry } from './types'

export function getGroupWindowSuccessRate(
  group: GroupStatusEntry
): number | null {
  if (
    !Number.isFinite(group.request_count) ||
    group.request_count <= 0 ||
    !Number.isFinite(group.success_rate) ||
    group.success_rate < 0 ||
    group.success_rate > 100
  ) {
    return null
  }
  return group.success_rate
}

export function formatGroupSuccessRate(group: GroupStatusEntry): string {
  return formatPercent(getGroupWindowSuccessRate(group))
}

export function formatGroupDuration(value: number): string {
  if (!value || value < 0) return '-'
  if (value >= 1000) return `${formatNumber(value / 1000)}s`
  return `${formatNumber(value)}ms`
}

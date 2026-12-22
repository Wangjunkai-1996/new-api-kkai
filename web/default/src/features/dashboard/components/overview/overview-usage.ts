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
import { queryOptions } from '@tanstack/react-query'

import { getUserQuotaDates } from '@/features/dashboard/api'
import {
  buildQueryParams,
  resolveDashboardTimeRange,
} from '@/features/dashboard/lib/filters'
import { calculateDashboardStats } from '@/features/dashboard/lib/stats'
import { privateUserQueryKey } from '@/lib/private-query-cache'
import { requireServerSuccess } from '@/lib/server-error-message'
import { shiftChartBucket } from '@/lib/time'

export function overviewUsageOptions(props: {
  userId: number
  role: number
  host: string
  isAdmin: boolean
  username?: string
  rangeSelection: number | ReturnType<typeof resolveDashboardTimeRange>
}) {
  return queryOptions({
    queryKey: privateUserQueryKey(
      props.userId,
      props.host,
      'dashboard',
      'overview',
      'usage-trend',
      props.role,
      props.isAdmin,
      props.username || null,
      props.rangeSelection
    ),
    queryFn: async ({ signal }) => {
      const { rangeSelection, username } = props
      const range =
        typeof rangeSelection === 'number'
          ? resolveDashboardTimeRange({ presetDays: rangeSelection })
          : rangeSelection
      // The API stores hourly buckets and includes both endpoints.
      if (rangeSelection === 1) {
        range.start_timestamp = shiftChartBucket(
          range.end_timestamp,
          'hour',
          -23
        )
      }
      const response = requireServerSuccess(
        await getUserQuotaDates(
          buildQueryParams(range, { username }),
          props.isAdmin,
          signal
        )
      )
      const rows = (response.data ?? []).filter(
        ({ created_at }) =>
          Number.isSafeInteger(created_at) &&
          created_at > 0 &&
          created_at >= range.start_timestamp &&
          created_at <= range.end_timestamp
      )
      return { rows, range, stats: calculateDashboardStats(rows) }
    },
    staleTime: 60_000,
    retry: false,
  })
}

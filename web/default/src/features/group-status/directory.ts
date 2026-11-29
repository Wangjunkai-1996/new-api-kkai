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

import {
  normalizeApiKeyGroupSearch,
  resolveApiKeyGroupFamily,
} from '@/features/keys/lib/api-key-group-family'
import { getUserGroupDisplayName } from '@/lib/group-display'

import { sortGroupStatuses } from './status'
import type {
  GroupStatusCounts,
  GroupStatusEntry,
  GroupStatusFilter,
} from './types'

export function indexGroupDirectory(groups: GroupStatusEntry[]) {
  const counts: GroupStatusCounts = {
    all: groups.length,
    healthy: 0,
    attention: 0,
    unknown: 0,
  }
  const families = new Set<string>()
  const rows = sortGroupStatuses(groups).map((group) => {
    const label = getUserGroupDisplayName(group.group, group)
    const family = resolveApiKeyGroupFamily({ value: group.group, label }).name
    const status = group.stale ? 'unknown' : group.confidence_status
    let bucket: 'healthy' | 'attention' | 'unknown' = 'healthy'
    if (status === 'unknown') bucket = 'unknown'
    if (status === 'unstable' || status === 'unavailable') bucket = 'attention'
    counts[bucket]++
    families.add(family)
    const search = normalizeApiKeyGroupSearch(
      [label, group.group, group.desc].join(' ')
    )
    return { group, family, status, bucket, search }
  })
  return { counts, families: [...families].sort(), rows }
}

export function filterGroupDirectory(
  directory: ReturnType<typeof indexGroupDirectory>,
  query: string,
  status: GroupStatusFilter,
  family: string
) {
  const terms = normalizeApiKeyGroupSearch(query).split(' ').filter(Boolean)
  return directory.rows
    .filter(
      (row) =>
        (status === 'all' || status === row.status || status === row.bucket) &&
        (family === 'all' || family === row.family) &&
        terms.every((term) => row.search.includes(term))
    )
    .map((row) => row.group)
}

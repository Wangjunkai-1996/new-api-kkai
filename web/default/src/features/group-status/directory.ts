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

import { getGroupHealthEvidence } from './health-evidence'
import { GROUP_STATUS_META } from './status'
import type {
  GroupStatusCounts,
  GroupStatusEntry,
  GroupStatusFilter,
  GroupStatusWindow,
} from './types'

const priorityFamilies = ['OpenAI', 'Claude', 'Gemini']
const naturalNameOrder = new Intl.Collator(undefined, { numeric: true })

export type GroupDirectoryRow = ReturnType<
  typeof indexGroupDirectory
>['rows'][number]

export function indexGroupDirectory(
  groups: GroupStatusEntry[],
  window: GroupStatusWindow
) {
  const counts: GroupStatusCounts = {
    all: groups.length,
    healthy: 0,
    attention: 0,
    unknown: 0,
  }
  const families = new Set<string>()
  const rows = groups.map((group) => {
    const label = getUserGroupDisplayName(group.group, group)
    const family = resolveApiKeyGroupFamily({ value: group.group, label }).name
    const evidence = getGroupHealthEvidence(group, window)
    const status = evidence.status
    const familyIndex = priorityFamilies.indexOf(family)
    const familyRank = familyIndex < 0 ? priorityFamilies.length : familyIndex
    let tier = familyIndex < 0 ? 1 : 0
    if (status === 'unavailable') tier = 2
    let bucket: 'healthy' | 'attention' | 'unknown' = 'healthy'
    if (status === 'unknown') bucket = 'unknown'
    if (status === 'unstable' || status === 'unavailable') bucket = 'attention'
    counts[bucket]++
    families.add(family)
    const search = normalizeApiKeyGroupSearch(
      [label, group.group, group.desc].join(' ')
    )
    return { group, label, family, evidence, tier, familyRank, bucket, search }
  })
  rows.sort(
    (left, right) =>
      left.tier - right.tier ||
      GROUP_STATUS_META[right.evidence.status].rank -
        GROUP_STATUS_META[left.evidence.status].rank ||
      left.familyRank - right.familyRank ||
      naturalNameOrder.compare(left.label, right.label) ||
      left.group.group.localeCompare(right.group.group)
  )
  return { counts, families: [...families].sort(), rows }
}

export function filterGroupDirectory(
  directory: ReturnType<typeof indexGroupDirectory>,
  query: string,
  status: GroupStatusFilter,
  family: string
) {
  const terms = normalizeApiKeyGroupSearch(query).split(' ').filter(Boolean)
  return directory.rows.filter(
    (row) =>
      (status === 'all' ||
        status === row.evidence.status ||
        status === row.bucket) &&
      (family === 'all' || family === row.family) &&
      terms.every((term) => row.search.includes(term))
  )
}

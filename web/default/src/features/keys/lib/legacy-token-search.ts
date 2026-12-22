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
  getUserGroupDisplayName,
  type UserGroupInfo,
} from '@/lib/group-display'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getApiKeys } from '../api'
import { API_KEY_STATUS, CUSTOM_GROUP } from '../constants'
import type { ApiKey, SearchApiKeysParams } from '../types'

// Old servers cannot combine filters. Read only the masked list, never send
// a search term to the legacy GET endpoint or resolve keys while searching.
export async function getLegacyTokens(signal: AbortSignal) {
  const tokens = new Map<number, ApiKey>()
  let lastPage = 1
  for (let p = 1; p <= lastPage; p++) {
    signal.throwIfAborted()
    const page = requireServerSuccess(await getApiKeys({ p, size: 100 })).data
    if (!page?.items?.length) break
    if (p === 1) {
      lastPage = Math.ceil(page.total / (page.page_size || page.items.length))
    }
    const previous = tokens.size
    for (const token of page.items) tokens.set(token.id, token)
    if (tokens.size === previous) break
  }
  return { items: [...tokens.values()], total: tokens.size }
}

export function filterLegacyTokens(
  items: ApiKey[],
  filters: SearchApiKeysParams,
  groups?: Record<string, UserGroupInfo>
) {
  const {
    q = '',
    token = '',
    route,
    attention,
    status,
    p = 1,
    size = 20,
  } = filters
  const term = q.toLowerCase()
  const prefix = q.replace(/^sk-/, '')
  const key = token.replace(/^sk-/, '')
  const cutoff = Math.floor(Date.now() / 1000) + 7 * 86400
  const matches = items.filter((item) => {
    if (status?.length && !status.includes(item.status)) return false
    if (route && (route === 'custom') !== (item.group === CUSTOM_GROUP)) {
      return false
    }
    if (
      attention &&
      item.status !== API_KEY_STATUS.EXPIRED &&
      item.status !== API_KEY_STATUS.EXHAUSTED &&
      (item.expired_time === -1 || item.expired_time > cutoff) &&
      (item.unlimited_quota || item.remain_quota > 0)
    ) {
      return false
    }
    const masked = item.key.replace(/^sk-/, '')
    if (key && !masked.startsWith(key)) return false
    if (
      !term ||
      item.name.toLowerCase().includes(term) ||
      (prefix.length >= 2 && masked.startsWith(prefix)) ||
      (item.model_limits_enabled &&
        item.model_limits?.toLowerCase().includes(term))
    ) {
      return true
    }
    return [item.group, ...(item.auto_groups ?? [])].some(
      (id) =>
        id &&
        (id.toLowerCase().includes(term) ||
          getUserGroupDisplayName(id, groups?.[id])
            .toLowerCase()
            .includes(term))
    )
  })
  return {
    items: matches.slice((p - 1) * size, p * size),
    total: matches.length,
  }
}

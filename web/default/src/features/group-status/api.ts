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

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type {
  GroupStatusResponse,
  GroupStatusResult,
  GroupStatusWindow,
} from './types'

export async function getGroupStatus(
  window: GroupStatusWindow,
  signal?: AbortSignal
): Promise<GroupStatusResult> {
  const response = await api.get<GroupStatusResponse>('/api/status/groups', {
    params: { window },
    signal,
    disableDuplicate: true,
  })
  if (!response.data.success || !response.data.data) {
    throw new Error(response.data.message || 'Failed to load group status')
  }
  return response.data.data
}

export function groupStatusQueryOptions(window: GroupStatusWindow) {
  const { auth } = useAuthStore.getState()
  return queryOptions({
    queryKey: [
      'kkai',
      'group-status',
      window,
      location.host,
      auth.user?.id,
      auth.user?.role,
      auth.session?.sid,
    ],
    queryFn: ({ signal }) => getGroupStatus(window, signal),
    gcTime: 0,
    staleTime: window === 'now' ? 10_000 : 30_000,
    refetchInterval: window === 'now' ? 15_000 : false,
    refetchIntervalInBackground: false,
  })
}

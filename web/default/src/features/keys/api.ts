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
import { api } from '@/lib/api'

import type {
  ApiKey,
  ApiResponse,
  GetApiKeysParams,
  GetApiKeysResponse,
  SearchApiKeysParams,
  ApiKeyFormData,
  TokenAutoGroupsConfig,
} from './types'

// ============================================================================
// API Key Management
// ============================================================================

// A cancellable lookup must not share another caller's in-flight GET.
async function getTokenData<T>(url: string, signal?: AbortSignal): Promise<T> {
  const res = signal
    ? await api.get<T>(url, { signal, disableDuplicate: true })
    : await api.get<T>(url)
  return res.data
}

export type TokenConnection = {
  total: number
  preferred?: Pick<
    ApiKey,
    | 'id'
    | 'name'
    | 'key'
    | 'status'
    | 'expired_time'
    | 'unlimited_quota'
    | 'remain_quota'
  >
  model?: string
}

export function getTokenConnection(signal: AbortSignal) {
  return getTokenData<ApiResponse<TokenConnection>>(
    '/api/token/connection',
    signal
  )
}

// Get paginated API keys list
export function getApiKeys(
  params: GetApiKeysParams = {},
  signal?: AbortSignal
): Promise<GetApiKeysResponse> {
  const { p = 1, size = 10 } = params
  return getTokenData(`/api/token/?p=${p}&size=${size}`, signal)
}

// Search API keys by keyword or token (with pagination)
export async function searchApiKeys(
  params: SearchApiKeysParams
): Promise<GetApiKeysResponse> {
  const { p = 1, size = 20, ...filters } = params
  const res = await api.post(`/api/token/search?p=${p}&size=${size}`, filters)
  return res.data
}

// Get single API key by ID
export async function getApiKey(id: number): Promise<ApiResponse<ApiKey>> {
  const res = await api.get(`/api/token/${id}`)
  return res.data
}

// Create a new API key
export async function createApiKey(
  data: ApiKeyFormData
): Promise<ApiResponse<{ id: number }>> {
  const res = await api.post('/api/token/', data)
  return res.data
}

type TokenSettings = ApiKeyFormData & { confirm_custom_group_exit?: true }

export async function patchApiKey(
  id: number,
  changes: Partial<TokenSettings>
): Promise<ApiResponse<ApiKey>> {
  const res = await api.patch(`/api/token/${id}`, changes)
  return res.data
}

export async function updateApiKey(
  data: TokenSettings & { id: number }
): Promise<ApiResponse<ApiKey>> {
  const res = await api.put('/api/token/', data)
  return res.data
}

// Update only the token group so quota and other token settings cannot be
// overwritten by a stale list row.
export async function updateApiKeyGroup(
  id: number,
  group: string
): Promise<ApiResponse<ApiKey>> {
  const res = await api.patch(
    `/api/token/${id}/group`,
    { group },
    { skipBusinessError: true, skipErrorHandler: true }
  )
  return res.data
}

// Delete a single API key
export async function deleteApiKey(id: number): Promise<ApiResponse> {
  const res = await api.delete(`/api/token/${id}/`)
  return res.data
}

// Batch delete multiple API keys
export async function batchDeleteApiKeys(
  ids: number[]
): Promise<ApiResponse<number>> {
  const res = await api.post('/api/token/batch', { ids })
  return res.data
}

// Update API key status (enable/disable)
export async function updateApiKeyStatus(
  id: number,
  status: number
): Promise<ApiResponse<ApiKey>> {
  const res = await api.put('/api/token/?status_only=true', { id, status })
  return res.data
}

// Fetch the real (unmasked) key for a token by ID
export async function fetchTokenKey(
  id: number
): Promise<{ success: boolean; message?: string; data?: { key: string } }> {
  const res = await api.post(`/api/token/${id}/key`)
  return res.data
}

// Batch fetch real (unmasked) keys for multiple tokens
export async function fetchTokenKeysBatch(ids: number[]): Promise<{
  success: boolean
  message?: string
  data?: { keys: Record<number, string> }
}> {
  const res = await api.post('/api/token/batch/keys', { ids })
  return res.data
}

export function getTokenModels(
  tokenId: number,
  signal?: AbortSignal
): Promise<ApiResponse<string[]>> {
  return getTokenData(`/api/token/${tokenId}/models`, signal)
}

export async function getTokenAutoGroups(
  group = 'auto'
): Promise<ApiResponse<TokenAutoGroupsConfig>> {
  const response = await api.get<ApiResponse<TokenAutoGroupsConfig>>(
    '/api/token/auto-groups',
    {
      params: { group },
    }
  )
  return response.data
}

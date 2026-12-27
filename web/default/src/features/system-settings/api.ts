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
import { isAxiosError } from 'axios'
import { t } from 'i18next'

import { announcementImageUrl } from '@/lib/announcement-images'
import { api } from '@/lib/api'

import type {
  ConfirmPaymentComplianceResponse,
  FetchUpstreamRatiosRequest,
  LogCleanupTask,
  SystemOptionsResponse,
  SystemTaskListResponse,
  SystemTaskFilters,
  SystemTaskResponse,
  UpdateOptionRequest,
  UpdateOptionResponse,
  UpdatePasskeyDomainsRequest,
  UpdatePasskeyDomainsResponse,
  UpstreamChannelsResponse,
  UpstreamRatiosResponse,
} from './types'

export async function getSystemOptions() {
  const res = await api.get<SystemOptionsResponse>('/api/option/')
  return res.data
}

export async function getGroupCandyCatalog() {
  const res = await api.get<{
    success: boolean
    data: Record<string, string[]>
  }>('/api/option/group_candy_models')
  return res.data
}

export async function updateSystemOption(request: UpdateOptionRequest) {
  const res = await api.put<UpdateOptionResponse>('/api/option/', request)
  return res.data
}

export async function updatePasskeyDomains(
  request: UpdatePasskeyDomainsRequest
) {
  const res = await api.put<UpdatePasskeyDomainsResponse>(
    '/api/option/passkey/domains',
    request,
    {
      validateStatus: (status) =>
        (status >= 200 && status < 300) || status === 409,
    }
  )
  return res.data
}

export async function confirmPaymentCompliance() {
  const res = await api.post<ConfirmPaymentComplianceResponse>(
    '/api/option/payment_compliance',
    { confirmed: true }
  )
  return res.data
}

export async function startLogCleanupTask(targetTimestamp: number) {
  const res = await api.post<SystemTaskResponse<LogCleanupTask>>(
    '/api/system-task/log-cleanup',
    null,
    {
      params: { target_timestamp: targetTimestamp },
    }
  )
  return res.data
}

export async function getCurrentLogCleanupTask() {
  const res = await api.get<SystemTaskResponse<LogCleanupTask | null>>(
    '/api/system-task/current',
    {
      params: { type: 'log_cleanup' },
    }
  )
  return res.data
}

export async function getSystemTask(taskId: string) {
  const res = await api.get<SystemTaskResponse<LogCleanupTask>>(
    `/api/system-task/${taskId}`
  )
  return res.data
}

export async function listSystemTasks(
  limit = 20,
  filters: SystemTaskFilters = {}
) {
  const res = await api.get<SystemTaskListResponse>('/api/system-task/list', {
    params: { limit, ...filters },
  })
  return res.data
}

export async function resetModelRatios() {
  const res = await api.post<UpdateOptionResponse>(
    '/api/option/rest_model_ratio'
  )
  return res.data
}

export async function getUpstreamChannels() {
  const res = await api.get<UpstreamChannelsResponse>(
    '/api/ratio_sync/channels'
  )
  return res.data
}

export async function fetchUpstreamRatios(request: FetchUpstreamRatiosRequest) {
  const res = await api.post<UpstreamRatiosResponse>(
    '/api/ratio_sync/fetch',
    request
  )
  return res.data
}

export async function uploadAnnouncementImage({
  file,
  signal,
}: {
  file: File
  signal: AbortSignal
}) {
  if (
    !file.size ||
    file.size > 5 * 1024 * 1024 ||
    !['image/jpeg', 'image/png', 'image/webp'].includes(file.type)
  ) {
    throw new Error(t('Choose a JPEG, PNG or WebP image up to 5 MiB.'))
  }

  const body = new FormData()
  body.append('file', file)
  try {
    const response = await api.post('/api/option/announcement_image', body, {
      signal,
      timeout: 30000,
      skipErrorHandler: true,
    })
    const url = response.data?.data?.url
    if (
      response.data?.success &&
      typeof url === 'string' &&
      announcementImageUrl.test(url)
    ) {
      return url
    }
  } catch (error) {
    if (!isAxiosError(error)) {
      throw new Error(t('Image upload failed. Try again.'))
    }
    const status = error.response?.status
    const code = error.response?.data?.code
    if (code === 'AUTH_ORIGIN_FORBIDDEN') {
      throw new Error(
        t(
          'Upload blocked because the page origin is not trusted. Check the console domain and proxy settings.'
        )
      )
    }
    if (
      code === 'AUTH_SESSION_REQUIRED' ||
      code === 'AUTH_INSUFFICIENT_PRIVILEGE'
    ) {
      throw new Error(
        t('Sign in as a platform root administrator to upload images.')
      )
    }
    if (status === 401) throw new Error(t('Session expired!'))
    if (status === 403) throw new Error(t('Forbidden'))
    if (status === 400 || status === 413) {
      throw new Error(
        t(
          'Use a valid JPEG, PNG or WebP image up to 5 MiB and 4096 pixels per side.'
        )
      )
    }
    if (status === 429) {
      throw new Error(t('Too many requests. Please wait before trying again.'))
    }
    if (
      status === 503 &&
      (!code || code === 'ANNOUNCEMENT_IMAGE_STORAGE_UNAVAILABLE')
    ) {
      throw new Error(t('Image storage is unavailable. Try again later.'))
    }
    if (status) {
      throw new Error(t('Image upload failed (HTTP {{status}}).', { status }))
    }
    if (error.code === 'ECONNABORTED' || error.code === 'ETIMEDOUT') {
      throw new Error(t('Image upload timed out. Try again.'))
    }
    throw new Error(
      t('Could not reach the upload service. Check your connection.')
    )
  }
  throw new Error(t('Invalid response'))
}

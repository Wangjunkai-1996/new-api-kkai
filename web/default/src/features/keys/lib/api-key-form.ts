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
import type { TFunction } from 'i18next'
import { z } from 'zod'

import { isAutoGroupName } from '@/lib/auto-groups'
import { parseQuotaFromDollars, quotaUnitsToDollars } from '@/lib/format'

import { CUSTOM_GROUP, DEFAULT_GROUP } from '../constants'
import type { ApiKey, ApiKeyFormData } from '../types'

// ============================================================================
// Form Schema
// ============================================================================

export function getApiKeyFormSchema(
  t: TFunction,
  maxAutoGroups = 5,
  autoGroupNames?: ReadonlySet<string>,
  availableAutoGroups?: readonly string[]
) {
  const autoGroupLimit =
    Number.isInteger(maxAutoGroups) && maxAutoGroups > 0 ? maxAutoGroups : 5

  return z
    .object({
      name: z.string().min(1, t('Please enter a name')),
      remain_quota_dollars: z.number().optional(),
      expired_time: z.date().nullable(),
      unlimited_quota: z.boolean(),
      model_limits: z.array(z.string()),
      allow_ips: z.string().optional(),
      allow_user_quota_query: z.boolean(),
      group: z.string().optional(),
      auto_groups_mode: z.enum(['inherit', 'custom']),
      auto_groups: z.array(z.string()),
      cross_group_retry: z.boolean().optional(),
      tokenCount: z.number().min(1).optional(),
    })
    .superRefine((data, ctx) => {
      if (data.group === CUSTOM_GROUP && autoGroupNames?.has(CUSTOM_GROUP)) {
        const groups = data.auto_groups
        if (data.auto_groups_mode !== 'custom' || groups.length === 0) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Select at least one group'),
          })
        } else if (groups.length > autoGroupLimit) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Select up to {{max}} groups', { max: autoGroupLimit }),
          })
        } else if (
          new Set(groups).size !== groups.length ||
          groups.some(
            (group) =>
              !group.trim() ||
              autoGroupNames.has(group) ||
              !availableAutoGroups?.includes(group)
          )
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Remove duplicate or unavailable groups before saving.'),
          })
        }
      } else if (isAutoGroupName(data.group, autoGroupNames)) {
        if (
          data.auto_groups_mode === 'custom' &&
          data.auto_groups.length === 0
        ) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t(
              'Select at least one Auto group or restore the default order.'
            ),
          })
        }

        if (data.auto_groups.length > autoGroupLimit) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Select at most {{max}} Auto groups', {
              max: autoGroupLimit,
            }),
          })
        }

        if (new Set(data.auto_groups).size !== data.auto_groups.length) {
          ctx.addIssue({
            code: 'custom',
            path: ['auto_groups'],
            message: t('Auto groups must not contain duplicates'),
          })
        }
      }

      if (
        data.group !== CUSTOM_GROUP &&
        isAutoGroupName(data.group, autoGroupNames) &&
        data.auto_groups_mode === 'custom' &&
        availableAutoGroups &&
        data.auto_groups.some((group) => !availableAutoGroups.includes(group))
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['auto_groups'],
          message: t(
            'Some selected groups are no longer available. Remove them or restore the default order.'
          ),
        })
      }
      if (data.unlimited_quota) {
        return
      }

      if (
        data.remain_quota_dollars === undefined ||
        data.remain_quota_dollars < 0
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['remain_quota_dollars'],
          message: t('Quota must be zero or greater'),
        })
      }
    })
}

export type ApiKeyFormValues = z.infer<ReturnType<typeof getApiKeyFormSchema>>

// ============================================================================
// Form Defaults
// ============================================================================

export const API_KEY_FORM_DEFAULT_VALUES: ApiKeyFormValues = {
  name: '',
  remain_quota_dollars: 10,
  expired_time: null,
  unlimited_quota: true,
  model_limits: [],
  allow_ips: '',
  allow_user_quota_query: true,
  group: DEFAULT_GROUP,
  auto_groups_mode: 'inherit',
  auto_groups: [],
  cross_group_retry: true,
  tokenCount: 1,
}

export function getApiKeyFormDefaultValues(
  defaultUseAutoGroup: boolean
): ApiKeyFormValues {
  return {
    ...API_KEY_FORM_DEFAULT_VALUES,
    group: defaultUseAutoGroup ? 'auto' : DEFAULT_GROUP,
    auto_groups_mode: 'inherit',
    auto_groups: [],
    cross_group_retry: defaultUseAutoGroup,
  }
}

// ============================================================================
// Form Data Transformation
// ============================================================================

/**
 * Transform form data to API payload
 */
export function transformFormDataToPayload(
  data: ApiKeyFormValues,
  autoGroupNames?: ReadonlySet<string>
): ApiKeyFormData {
  return {
    name: data.name,
    remain_quota: data.unlimited_quota
      ? 0
      : parseQuotaFromDollars(data.remain_quota_dollars || 0),
    expired_time: data.expired_time
      ? Math.floor(data.expired_time.getTime() / 1000)
      : -1,
    unlimited_quota: data.unlimited_quota,
    model_limits_enabled: data.model_limits.length > 0,
    model_limits: data.model_limits.join(','),
    allow_ips: data.allow_ips || '',
    allow_user_quota_query: data.allow_user_quota_query,
    group: data.group || '',
    auto_groups:
      isAutoGroupName(data.group, autoGroupNames) &&
      data.auto_groups_mode === 'custom'
        ? data.auto_groups
        : [],
    cross_group_retry: isAutoGroupName(data.group, autoGroupNames)
      ? !!data.cross_group_retry
      : false,
  }
}

/**
 * Transform API key data to form defaults
 */
export function transformApiKeyToFormDefaults(
  apiKey: ApiKey
): ApiKeyFormValues {
  const storedAutoGroups = apiKey.auto_groups ?? []
  const autoGroups = [...storedAutoGroups]
  const autoGroupsMode = storedAutoGroups.length > 0 ? 'custom' : 'inherit'

  return {
    name: apiKey.name,
    remain_quota_dollars: apiKey.unlimited_quota
      ? 0
      : quotaUnitsToDollars(apiKey.remain_quota),
    expired_time:
      apiKey.expired_time > 0 ? new Date(apiKey.expired_time * 1000) : null,
    unlimited_quota: apiKey.unlimited_quota,
    model_limits: apiKey.model_limits
      ? apiKey.model_limits.split(',').filter(Boolean)
      : [],
    allow_ips: apiKey.allow_ips || '',
    allow_user_quota_query: !!apiKey.allow_user_quota_query,
    group: apiKey.group || DEFAULT_GROUP,
    auto_groups_mode: autoGroupsMode,
    auto_groups: autoGroups,
    cross_group_retry: !!apiKey.cross_group_retry,
    tokenCount: 1,
  }
}

// Compare against the snapshot used to initialize the form, never a refetch.
// An untouched quota must not be round-tripped through currency conversion.
export function getApiKeyChanges(
  saved: ApiKey,
  data: ApiKeyFormValues,
  payload: ApiKeyFormData
) {
  const initial = transformApiKeyToFormDefaults(saved)
  const changes: Partial<ApiKeyFormData> = {}
  if (data.name !== initial.name) changes.name = payload.name
  if (data.expired_time?.getTime() !== initial.expired_time?.getTime()) {
    changes.expired_time = payload.expired_time
  }
  if (data.unlimited_quota !== initial.unlimited_quota) {
    changes.unlimited_quota = payload.unlimited_quota
    changes.remain_quota = payload.remain_quota
  } else if (
    !data.unlimited_quota &&
    data.remain_quota_dollars !== initial.remain_quota_dollars
  ) {
    changes.remain_quota = payload.remain_quota
  }
  if (data.allow_ips !== initial.allow_ips) {
    changes.allow_ips = payload.allow_ips
  }
  if (
    payload.allow_user_quota_query !== undefined &&
    data.allow_user_quota_query !== initial.allow_user_quota_query
  ) {
    changes.allow_user_quota_query = payload.allow_user_quota_query
  }
  if (payload.model_limits !== initial.model_limits.join(',')) {
    changes.model_limits = payload.model_limits
    changes.model_limits_enabled = payload.model_limits_enabled
  }
  if (
    data.group !== initial.group ||
    (payload.auto_groups &&
      (data.auto_groups_mode !== initial.auto_groups_mode ||
        JSON.stringify(data.auto_groups) !==
          JSON.stringify(initial.auto_groups) ||
        data.cross_group_retry !== initial.cross_group_retry))
  ) {
    changes.group = payload.group
    changes.auto_groups = payload.auto_groups
    changes.cross_group_retry = payload.cross_group_retry
  }
  return changes
}

export function hasSameTokenSettings(saved: ApiKey, latest: ApiKey) {
  const fields = [
    'id',
    'name',
    'expired_time',
    'unlimited_quota',
    'remain_quota',
    'allow_ips',
    'allow_user_quota_query',
    'model_limits_enabled',
    'model_limits',
    'group',
    'cross_group_retry',
  ] as const
  return (
    fields.every((field) => saved[field] === latest[field]) &&
    JSON.stringify(saved.auto_groups ?? []) ===
      JSON.stringify(latest.auto_groups ?? [])
  )
}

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
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { getPreviewText } from '@/features/dashboard/lib/text'
import { getAnnouncementKey } from '@/hooks/use-notifications'
import { useStatus } from '@/hooks/use-status'
import { publicApiAddress } from '@/lib/host-scope'
import { useNotificationStore } from '@/stores/notification-store'

import type { AnnouncementItem, ApiInfoItem, FAQItem } from '../types'

/**
 * Get specific list from status data
 */
export function useStatusData<T = unknown>(
  enabledKey: string,
  dataKey: string
): { items: T[]; loading: boolean } {
  const { status, loading } = useStatus()
  const enabled = status ? status[enabledKey] !== false : false
  const items = (enabled ? status?.[dataKey] || [] : []) as T[]

  return { items, loading }
}

/**
 * Get API info list
 */
export function useApiInfo() {
  const { items, loading } = useStatusData<ApiInfoItem>(
    'api_info_enabled',
    'api_info'
  )
  return {
    items: items
      .filter((item) => typeof item?.url === 'string' && item.url.trim())
      .map((item) => ({ ...item, url: publicApiAddress(item.url) })),
    loading,
  }
}

/**
 * Get announcements list
 */
export function useAnnouncements() {
  return useStatusData<AnnouncementItem>(
    'announcements_enabled',
    'announcements'
  )
}

/**
 * Get FAQ list
 */
export function useFAQ() {
  return useStatusData<FAQItem>('faq_enabled', 'faq')
}

/**
 * Get dashboard content panel visibility
 */
export function useDashboardContentVisibility() {
  const { status } = useStatus()
  const hasStatus = Boolean(status)

  return {
    apiInfo: hasStatus && status?.api_info_enabled !== false,
    announcements: hasStatus && status?.announcements_enabled !== false,
    faq: hasStatus && status?.faq_enabled !== false,
    uptimeKuma: hasStatus && status?.uptime_kuma_enabled !== false,
  }
}

function announcementCategory(item: AnnouncementItem) {
  if (item.type === 'warning' || item.type === 'error') return 'important'
  if (/开票|發票|invoice/i.test(item.content)) return 'important'
  const text = [item.content, item.extra].join(' ')
  if (
    /会员|會員|费率|費率|倍率|订阅|訂閱|membership|pricing|discount|subscription/i.test(
      text
    )
  ) {
    return 'membership'
  }
  if (
    item.type === 'success' ||
    /上线|上線|发布|發佈|新增|上新|更新|release|launch|update/i.test(text)
  ) {
    return 'release'
  }
  return 'general'
}

export function useOverviewAnnouncements(tenantNotice?: string) {
  const { t } = useTranslation()
  const { items, loading } = useAnnouncements()
  const [selected, setSelected] = useState<AnnouncementItem | null>(null)
  const [filter, setFilter] = useState('all')
  const feedId = useId()
  const store = useNotificationStore()
  const categories = {
    important: t('Important notice'),
    membership: t('Membership rates'),
    release: t('New features'),
    general: t('Announcements'),
  }
  const tenant = tenantNotice !== undefined
  const list: AnnouncementItem[] = tenant ? [] : items
  if (tenantNotice) list.push({ content: tenantNotice })
  const notices = list
    .filter((item) => item?.content?.trim() || item?.extra?.trim())
    .map((item) => {
      const category = announcementCategory(item)
      const key = getAnnouncementKey({ ...item })
      const [first, ...rest] = (item.content || '').trim().split(/\n+/)
      return {
        item,
        key,
        category,
        date: item.publishDate?.split(/[T ]/)[0],
        title: getPreviewText(first, 120) || categories[category],
        excerpt: getPreviewText(
          rest.join(' ') || item.extra || first.slice(120),
          200
        ),
        label: categories[category],
        unread: tenant
          ? store.lastReadNotice !== tenantNotice
          : !store.readAnnouncementKeys.includes(key),
      }
    })
  return {
    notices,
    loading,
    feedId,
    filter,
    setFilter,
    filters: {
      all: t('All'),
      important: categories.important,
      membership: categories.membership,
      release: categories.release,
    },
    selected,
    setSelected,
    open(notice: (typeof notices)[number]) {
      setSelected(notice.item)
      if (tenant) store.markNoticeRead(notice.item.content)
      else store.markAnnouncementsRead([notice.key])
    },
  }
}

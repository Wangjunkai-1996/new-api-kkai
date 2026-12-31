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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'

import { useRefundNotifications } from '@/features/quality/api'
import { useMainAccount } from '@/features/quality/hooks'
import {
  markAllRequestNotificationsRead,
  markRequestNotificationRead,
  requestQueryKey,
} from '@/features/requests/api'
import { useRequestAvailability } from '@/features/requests/use-request-availability'
import { useSiteConfig } from '@/features/site-config'
import { useAnnouncementFeed } from '@/hooks/use-announcement-feed'
import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'
import { announcementKey } from '@/lib/announcements'
import { getNotice } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { getCurrentHost } from '@/lib/host-scope'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'
import { useNotificationStore } from '@/stores/notification-store'

export type NotificationTab = 'notice' | 'announcements' | 'requests'

/**
 * Hook to manage notifications (Notice + Announcements)
 * Provides unread counts and read status management
 */
export function useNotifications() {
  const queryClient = useQueryClient()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const { data: site } = useSiteConfig()
  const isTenant = (site?.tenant_id ?? 0) > 0
  const logsVisible = useIsSidebarModuleVisible('/usage-logs/common')
  const showRefunds = useMainAccount() && logsVisible
  const refunds = useRefundNotifications(showRefunds)
  const unreadRefunds =
    showRefunds && !refunds.isError ? (refunds.data?.unread_count ?? 0) : 0
  const requestAvailability = useRequestAvailability()
  const requestsEnabled = requestAvailability.available
  const [popoverOpen, setPopoverOpen] = useState(false)
  const [selectedTab, setActiveTab] = useState<NotificationTab>('notice')
  const activeTab =
    selectedTab === 'requests' && !requestsEnabled ? 'notice' : selectedTab
  const notificationsQueryKey = requestQueryKey(userId, 'notifications')
  const requestNotifications = requestAvailability.query
  const readRequestNotification = useMutation({
    mutationFn: markRequestNotificationRead,
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: notificationsQueryKey })
      void queryClient.invalidateQueries({
        queryKey: requestQueryKey(userId, 'list'),
      })
    },
    onError: (error) => handleServerError(error),
  })
  const readAllRequestNotifications = useMutation({
    mutationFn: markAllRequestNotificationsRead,
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: notificationsQueryKey })
      void queryClient.invalidateQueries({
        queryKey: requestQueryKey(userId, 'list'),
      })
    },
    onError: (error) => handleServerError(error),
  })
  const unreadRequestCount = requestsEnabled
    ? (requestNotifications.data?.unread_count ?? 0)
    : 0

  // Fetch Notice from API
  const {
    data: noticeResponse,
    isLoading: noticeLoading,
    refetch: refetchNotice,
  } = useQuery({
    queryKey: ['notice', getCurrentHost()],
    queryFn: async () => requireServerSuccess(await getNotice()),
    staleTime: 1000 * 60 * 5, // 5 minutes
    enabled: Boolean(site) && !isTenant,
  })

  const feed = useAnnouncementFeed()
  const announcements = feed.items
  const { lastReadNotice, markNoticeRead } = useNotificationStore()

  // Extract notice content
  const noticeContent = isTenant
    ? (site?.announcement ?? '').trim()
    : (noticeResponse?.data ?? '').trim()

  const noticeUnread = Boolean(
    noticeContent && noticeContent !== lastReadNotice
  )
  const unreadAnnouncements = announcements.filter(
    (item) => !feed.receipts[announcementKey(item)]?.read
  )
  const loading = noticeLoading || feed.loading

  // The timeline is a list. Only a deliberate action on an entry reads it.
  useEffect(() => {
    if (popoverOpen && !loading && activeTab === 'notice' && noticeUnread) {
      markNoticeRead(noticeContent)
    }
  }, [
    activeTab,
    loading,
    markNoticeRead,
    noticeContent,
    noticeUnread,
    popoverOpen,
  ])

  const handleOpenPopover = (tab?: NotificationTab) => {
    let next = activeTab
    if (
      noticeUnread &&
      !(activeTab === 'announcements' && unreadAnnouncements.length)
    ) {
      next = 'notice'
    } else if (unreadAnnouncements.length) {
      next = 'announcements'
    } else if (unreadRequestCount) {
      next = 'requests'
    } else if (
      activeTab === 'notice' &&
      !noticeContent &&
      announcements.length
    ) {
      next = 'announcements'
    }
    setActiveTab(tab ?? next)
    setPopoverOpen(true)
    if (requestAvailability.eligible) void requestNotifications.refetch()
  }

  return {
    // Data
    notice: noticeContent,
    announcements,
    unreadAnnouncements,
    markAnnouncementRead: (item: (typeof announcements)[number]) =>
      feed.record([item], { read: true }),
    loading,

    refundUpdates: showRefunds
      ? {
          unread: unreadRefunds,
          latest: refunds.isSuccess ? refunds.data.items?.[0] : undefined,
        }
      : undefined,
    // Unread counts
    unreadCount:
      Number(noticeUnread) +
      unreadAnnouncements.length +
      unreadRequestCount +
      unreadRefunds,
    unreadNoticeCount: Number(noticeUnread),
    unreadAnnouncementsCount: unreadAnnouncements.length,

    // Popover state
    popoverOpen,
    setPopoverOpen: (open: boolean) =>
      open ? handleOpenPopover() : setPopoverOpen(false),
    activeTab,
    setActiveTab,

    // Actions
    openPopover: handleOpenPopover,
    closePopover: () => setPopoverOpen(false),
    refetchNotice,
    requestUpdates: {
      enabled: requestsEnabled,
      items: requestsEnabled ? (requestNotifications.data?.items ?? []) : [],
      unreadCount: unreadRequestCount,
      loading: requestNotifications.isPending,
      error: requestNotifications.isError,
      markingAllRead: readAllRequestNotifications.isPending,
      onRead: (id: number) => readRequestNotification.mutate(id),
      onMarkAllRead: () => readAllRequestNotifications.mutate(),
      onRetry: () => {
        void requestNotifications.refetch()
      },
    },
  }
}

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
import { Link } from '@tanstack/react-router'
import type { TFunction } from 'i18next'
import { Bell, Inbox, Megaphone, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  AnnouncementEntry,
  type AnnouncementItem,
} from '@/components/announcement-entry'
import { AnnouncementImages } from '@/components/announcement-images'
import {
  RequestNotificationContent,
  type RequestUpdates,
} from '@/components/request-notification-content'
import { RichContent } from '@/components/rich-content'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Empty,
  EmptyDescription,
  EmptyHeader,
  EmptyMedia,
  EmptyTitle,
} from '@/components/ui/empty'
import {
  Popover,
  PopoverContent,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import type { NotificationTab } from '@/hooks/use-notifications'
import { splitNotice } from '@/lib/announcement-images'
import { announcementKey } from '@/lib/announcements'
import { cn } from '@/lib/utils'

interface NotificationPopoverProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  unreadCount: number
  unreadNoticeCount: number
  unreadAnnouncementsCount: number
  activeTab: NotificationTab
  onTabChange: (tab: NotificationTab) => void
  notice: string
  announcements: AnnouncementItem[]
  unreadAnnouncements: AnnouncementItem[]
  onReadAnnouncement: (item: AnnouncementItem) => void
  loading: boolean
  refundUpdates?: number
  requestUpdates: RequestUpdates
  className?: string
}

/**
 * Empty state component
 */
function EmptyState({
  icon,
  title,
  description,
}: {
  icon: React.ReactNode
  title: string
  description?: string
}) {
  return (
    <Empty className='min-h-48 border-0 p-4'>
      <EmptyHeader>
        <EmptyMedia variant='icon'>{icon}</EmptyMedia>
        <EmptyTitle>{title}</EmptyTitle>
        {description ? (
          <EmptyDescription>{description}</EmptyDescription>
        ) : null}
      </EmptyHeader>
    </Empty>
  )
}

/**
 * Notice tab content
 */
function NoticeContent({
  notice,
  loading,
  t,
}: {
  notice: string
  loading: boolean
  t: TFunction
}) {
  if (loading) {
    return (
      <EmptyState
        icon={<Bell />}
        title={t('Loading...')}
        description={t('Latest platform updates and notices')}
      />
    )
  }

  if (!notice) {
    return (
      <EmptyState icon={<Bell />} title={t('No announcements at this time')} />
    )
  }

  const { content, images } = splitNotice(notice)
  return (
    <ScrollArea className='h-[min(60dvh,33rem,calc(var(--available-height,100dvh)-6.75rem))] min-h-24'>
      <div className='space-y-4 p-5'>
        {content && <RichContent breaks content={content} />}
        <AnnouncementImages images={images} />
      </div>
    </ScrollArea>
  )
}

/**
 * Announcements tab content
 */
function AnnouncementsContent({
  announcements,
  unreadAnnouncements,
  onReadAnnouncement,
  loading,
}: {
  announcements: AnnouncementItem[]
  unreadAnnouncements: AnnouncementItem[]
  onReadAnnouncement: (item: AnnouncementItem) => void
  loading: boolean
}) {
  const { t } = useTranslation()
  if (loading) {
    return (
      <EmptyState
        icon={<Megaphone />}
        title={t('Loading...')}
        description={t('Latest platform updates and notices')}
      />
    )
  }

  if (announcements.length === 0) {
    return (
      <EmptyState icon={<Megaphone />} title={t('No system announcements')} />
    )
  }

  return (
    <ScrollArea className='h-[min(60dvh,33rem,calc(var(--available-height,100dvh)-6.75rem))] min-h-24'>
      <ol className='px-4 pt-4 pb-5 sm:px-5'>
        {announcements.map((item) => (
          <li
            key={announcementKey(item)}
            className='after:bg-border relative pb-7 after:absolute after:top-9 after:bottom-1 after:left-4 after:w-px last:pb-0 last:after:hidden'
          >
            <AnnouncementEntry item={item} />
            {unreadAnnouncements.includes(item) && (
              <Button
                type='button'
                size='sm'
                variant='link'
                className='ml-10'
                onClick={() => onReadAnnouncement(item)}
              >
                {t('Mark as read')}
              </Button>
            )}
          </li>
        ))}
      </ol>
    </ScrollArea>
  )
}

/**
 * Notification popover with Notice and Announcements tabs
 */
export function NotificationPopover({
  open,
  onOpenChange,
  unreadCount,
  unreadNoticeCount,
  unreadAnnouncementsCount,
  activeTab,
  onTabChange,
  notice,
  announcements,
  unreadAnnouncements,
  onReadAnnouncement,
  loading,
  requestUpdates,
  refundUpdates,
  className,
}: NotificationPopoverProps) {
  const { t } = useTranslation()
  const tabs = [
    {
      value: 'notice',
      label: t('Notice'),
      icon: Bell,
      unread: unreadNoticeCount,
    },
    {
      value: 'announcements',
      label: t('Announcement timeline'),
      icon: Megaphone,
      unread: unreadAnnouncementsCount,
    },
    {
      value: 'requests',
      label: t('Request updates'),
      icon: Inbox,
      unread: requestUpdates.unreadCount,
    },
  ]
  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger
        render={
          <Button
            variant='ghost'
            size='icon'
            className={cn('relative size-9', className)}
            aria-label={t('Notifications')}
          />
        }
      >
        <Bell className='size-[1.2rem]' />
        {unreadCount > 0 ? (
          <Badge
            variant='destructive'
            className='absolute -top-1 -right-1 flex h-5 min-w-5 items-center justify-center px-1 text-[10px] font-semibold tabular-nums'
          >
            {unreadCount > 99 ? '99+' : unreadCount}
          </Badge>
        ) : null}
      </PopoverTrigger>

      <PopoverContent
        align='end'
        sideOffset={8}
        className='max-h-[var(--available-height)] w-[min(28rem,calc(100vw-1rem))] gap-0 overflow-y-auto overscroll-contain rounded-2xl p-0 shadow-xl'
      >
        <PopoverHeader className='flex-row items-center justify-between pt-3 pr-3 pb-1 pl-5'>
          <PopoverTitle className='text-lg font-semibold'>
            {t('Notification center')}
          </PopoverTitle>
          <Button
            size='icon'
            variant='ghost'
            aria-label={t('Close')}
            onClick={() => onOpenChange(false)}
          >
            <X aria-hidden />
          </Button>
        </PopoverHeader>
        {refundUpdates !== undefined && (
          <Link
            className='bg-muted/60 hover:bg-muted mx-4 my-1 flex items-center justify-between rounded-lg px-3 py-2 text-sm font-medium'
            to='/usage-logs'
            search={{ quality: 'notifications' }}
            onClick={() => onOpenChange(false)}
          >
            {t('GPT refunds')}
            {refundUpdates > 0 && (
              <Badge>
                {t('Unread')} · {refundUpdates}
              </Badge>
            )}
          </Link>
        )}

        <Tabs
          className='gap-0'
          value={activeTab}
          onValueChange={(value) => {
            if (
              value === 'notice' ||
              value === 'announcements' ||
              value === 'requests'
            ) {
              onTabChange(value)
            }
          }}
        >
          <TabsList
            variant='line'
            className='w-full gap-0 border-b px-2 py-0 group-data-horizontal/tabs:h-11'
          >
            {tabs.map((tab) =>
              tab.value !== 'requests' || requestUpdates.enabled ? (
                <TabsTrigger
                  key={tab.value}
                  value={tab.value}
                  title={tab.label}
                  className='text-muted-foreground after:bg-primary min-w-0 gap-1.5 rounded-none text-[13px] after:rounded-full group-data-horizontal/tabs:after:inset-x-3 group-data-horizontal/tabs:after:-bottom-px data-active:font-semibold'
                >
                  <tab.icon aria-hidden className='size-4 max-[400px]:hidden' />
                  <span className='truncate'>{tab.label}</span>
                  {tab.unread > 0 && (
                    <span
                      className='bg-primary size-1.5 shrink-0 rounded-full'
                      aria-label={t('Unread')}
                    />
                  )}
                </TabsTrigger>
              ) : null
            )}
          </TabsList>

          <TabsContent value='notice'>
            <NoticeContent notice={notice} loading={loading} t={t} />
          </TabsContent>
          {requestUpdates.enabled ? (
            <TabsContent value='requests' className='p-3'>
              <RequestNotificationContent
                updates={requestUpdates}
                onNavigate={() => onOpenChange(false)}
              />
            </TabsContent>
          ) : null}

          <TabsContent value='announcements'>
            <AnnouncementsContent
              announcements={announcements}
              unreadAnnouncements={unreadAnnouncements}
              onReadAnnouncement={onReadAnnouncement}
              loading={loading}
            />
          </TabsContent>
        </Tabs>
      </PopoverContent>
    </Popover>
  )
}

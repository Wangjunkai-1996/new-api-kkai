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
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { RichContent } from '@/components/rich-content'
import type { AnnouncementItem } from '@/features/dashboard/types'
import { formatDateTimeObject } from '@/lib/time'

interface AnnouncementDetailModalProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  announcement: AnnouncementItem | null
}

export function AnnouncementDetailModal(props: AnnouncementDetailModalProps) {
  const { t } = useTranslation()
  const announcement = props.announcement
  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Announcement Details')}
      description={
        announcement?.publishDate
          ? `${t('Published:')} ${formatDateTimeObject(new Date(announcement.publishDate))}`
          : undefined
      }
      contentClassName='rounded-[12px] bg-white sm:max-w-[540px] dark:bg-[#080f1d] dark:text-[#f1f6ff]'
      contentHeight='auto'
      bodyClassName='space-y-4 break-words text-[13.5px] leading-relaxed'
    >
      {announcement?.content && (
        <RichContent breaks content={announcement.content} />
      )}
      {announcement?.extra && (
        <RichContent
          breaks
          content={announcement.extra}
          className='text-muted-foreground'
        />
      )}
    </Dialog>
  )
}

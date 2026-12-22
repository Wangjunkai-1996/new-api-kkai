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
import { ChevronLeft, ChevronRight, Megaphone } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import type { useOverviewAnnouncements } from '../../hooks/use-status-data'
import { AnnouncementDetailModal } from './announcement-detail-dialog'

type Announcements = ReturnType<typeof useOverviewAnnouncements>

export function PinnedAnnouncementBar(props: { data: Announcements }) {
  const { t } = useTranslation()
  const [position, setPosition] = useState(0)
  const data = props.data
  const size = data.notices.length
  if (!size) return null
  const index = position % size
  const notice = data.notices[index]
  return (
    <section className='bulletin-bar' aria-label={t('Announcements')}>
      <button
        type='button'
        className='bulletin-main'
        onClick={() => data.open(notice)}
      >
        <span
          className={
            notice.category === 'important'
              ? 'bulletin-badge important'
              : 'bulletin-badge'
          }
        >
          {notice.label}
        </span>
        <span className='bulletin-text' aria-live='polite'>
          {notice.title}
        </span>
        <time className='bulletin-date mono'>{notice.date}</time>
      </button>
      <div className='bulletin-controls'>
        {size > 1 && (
          <>
            <span className='soft mono'>
              {index + 1}/{size}
            </span>
            <button
              type='button'
              className='tiny-btn'
              aria-label={t('Previous announcement')}
              onClick={() => setPosition((index + size - 1) % size)}
            >
              <ChevronLeft size={13} />
            </button>
            <button
              type='button'
              className='tiny-btn'
              aria-label={t('Next announcement')}
              onClick={() => setPosition((index + 1) % size)}
            >
              <ChevronRight size={13} />
            </button>
          </>
        )}
        <button
          type='button'
          className='tiny-btn'
          onClick={() => {
            data.setFilter('all')
            const feed = document.querySelector<HTMLElement>(
              `[id="${data.feedId}"]`
            )
            feed?.focus({ preventScroll: true })
            feed?.scrollIntoView({
              block: 'start',
              behavior: window.matchMedia('(prefers-reduced-motion: reduce)')
                .matches
                ? 'instant'
                : 'smooth',
            })
          }}
        >
          {t('All announcements')}
        </button>
      </div>
    </section>
  )
}

export function AnnouncementsPanel(props: { data: Announcements }) {
  const { t } = useTranslation()
  const data = props.data
  const filtered = data.notices.filter(
    (notice) => data.filter === 'all' || notice.category === data.filter
  )
  return (
    <section id={data.feedId} tabIndex={-1} className='surface notice-feed'>
      <header className='panel-bar'>
        <h3 className='panel-h2'>
          <Megaphone size={15} className='text-[var(--cyan)]' />
          {t('Platform announcements')}
        </h3>
        <div className='seg' role='group' aria-label={t('Filter')}>
          {Object.entries(data.filters).map(([value, label]) => (
            <button
              type='button'
              className='seg-btn'
              aria-pressed={data.filter === value}
              key={value}
              onClick={() => data.setFilter(value)}
            >
              {label}
            </button>
          ))}
        </div>
      </header>
      {filtered.length === 0 && (
        <p className='empty-zone soft'>
          {data.loading ? t('Loading') : t('No announcements at this time')}
        </p>
      )}
      {filtered.map((notice) => (
        <button
          key={notice.key}
          type='button'
          className='notice-row'
          onClick={() => data.open(notice)}
        >
          <span className='min-w-0 flex-1'>
            <span className='notice-title-line'>
              {notice.unread && (
                <span className='unread-dot'>
                  <span className='sr-only'>{t('Unread')}</span>
                </span>
              )}
              <span
                className={
                  notice.category === 'important'
                    ? 'bulletin-badge important'
                    : 'bulletin-badge'
                }
              >
                {notice.label}
              </span>
              <strong className='text-[13.5px] font-semibold'>
                {notice.title}
              </strong>
            </span>
            {notice.excerpt && (
              <span className='notice-excerpt'>{notice.excerpt}</span>
            )}
          </span>
          <time className='soft mono'>{notice.date}</time>
        </button>
      ))}
      <AnnouncementDetailModal
        open={!!data.selected}
        announcement={data.selected}
        onOpenChange={(open) => {
          if (!open) data.setSelected(null)
        }}
      />
    </section>
  )
}

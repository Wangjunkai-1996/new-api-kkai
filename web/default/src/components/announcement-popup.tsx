import { ArrowRight, Check, ChevronLeft, Megaphone, X } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import type { AnnouncementItem } from '@/components/announcement-entry'
import { AnnouncementImages } from '@/components/announcement-images'
import { RichContent } from '@/components/rich-content'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogTitle,
} from '@/components/ui/dialog'
import { toIntlLocale } from '@/i18n/languages'
import {
  announcementKey,
  announcementTitle,
  reminderDelay,
  type Receipt,
  type Receipts,
} from '@/lib/announcements'
import { cn } from '@/lib/utils'

import '@/styles/announcement-popup.css'

type Props = {
  queue: AnnouncementItem[]
  items: AnnouncementItem[]
  receipts: Receipts
  record: (items: AnnouncementItem[], receipt: Receipt) => void
  onDone: () => void
}

function AnnouncementPage({ item }: { item: AnnouncementItem }) {
  const { t } = useTranslation()
  const content = item.content?.trim() ?? ''
  const firstLine = content.split('\n')[0]
  // Keep links, images and long Markdown paragraphs intact in the body.
  const useFirstLine =
    !item.title?.trim() && firstLine.length <= 80 && !/[[<`]/.test(firstLine)
  const title = useFirstLine
    ? firstLine.replace(/^#{1,6}\s+/, '').replaceAll(/\*\*(.+?)\*\*/g, '$1')
    : item.title
  const body =
    title && useFirstLine ? content.slice(firstLine.length).trim() : content
  return (
    <>
      <AnnouncementImages cover images={item.images} />
      <div className='announcement-copy space-y-2'>
        <h3 className='text-lg leading-[1.4] font-semibold tracking-[-0.02em] text-pretty wrap-anywhere sm:text-[21px]'>
          {title || t('Announcement')}
        </h3>
        {body && (
          <RichContent
            breaks
            content={body}
            className='text-sm text-pretty wrap-anywhere text-(--announcement-subtle) [&_img]:max-h-60 [&_img]:object-contain [&_p]:leading-[1.85]'
          />
        )}
        {item.extra && (
          <RichContent
            breaks
            content={item.extra}
            className='text-muted-foreground text-xs wrap-anywhere'
          />
        )}
      </div>
    </>
  )
}

export default function AnnouncementPopup(props: Props) {
  const { t, i18n } = useTranslation()
  const [open, setOpen] = useState(true)
  const [{ cursor, previous }, setPage] = useState({ cursor: 0, previous: -1 })
  const [timeline, setTimeline] = useState<'list' | AnnouncementItem | null>(
    null
  )
  const listing = timeline === 'list'
  const detail = listing ? null : timeline
  const inTimeline = timeline !== null
  const popup = useRef<HTMLDivElement>(null)
  const scroller = useRef<HTMLDivElement>(null)
  const item = detail ?? props.queue[cursor]
  const next = props.queue.findIndex(
    (entry, index) =>
      index > cursor && !props.receipts[announcementKey(entry)]?.read
  )
  const last = next === -1
  const date = new Intl.DateTimeFormat(
    toIntlLocale(i18n.resolvedLanguage || i18n.language),
    { month: 'short', day: 'numeric' }
  )
  const total = props.queue.length
  const transition = previous !== -1 && !inTimeline
  const crossfade =
    transition && props.queue[previous].images?.length && item.images?.length

  function close(later = false) {
    if (!open) return
    props.record(
      props.queue
        .slice(cursor)
        .filter((entry) => !props.receipts[announcementKey(entry)]?.read),
      later ? { snoozedUntil: Date.now() + reminderDelay } : { dismissed: true }
    )
    setOpen(false)
  }

  function advance() {
    // Don't skip an unread page on a double click during its entrance.
    const copy = scroller.current?.querySelector('.entering .announcement-copy')
    if (
      copy
        ?.getAnimations?.()
        .some((animation) => animation.playState === 'running')
    ) {
      return
    }
    props.record([item], { read: true })
    if (last) {
      setOpen(false)
      return
    }
    setPage({ cursor: next, previous: cursor })
  }

  function toggleList() {
    setTimeline(listing ? null : 'list')
    setPage({ cursor, previous: -1 })
    if (scroller.current) scroller.current.scrollTop = 0
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(value) => {
        if (!value) close()
      }}
      onOpenChangeComplete={(value) => {
        if (!value) props.onDone()
      }}
    >
      <DialogContent
        ref={popup}
        initialFocus={popup}
        showCloseButton={false}
        aria-describedby={undefined}
        className='announcement-popup flex max-h-[85dvh] w-[calc(100%-2rem)] max-w-[560px] flex-col gap-0 overflow-hidden rounded-[16px] p-0 ring-0 max-[360px]:w-[calc(100%-1.25rem)] sm:max-w-[560px]'
      >
        <div className='flex h-14 shrink-0 items-center gap-1.5 pr-1.5 pl-3.5 sm:h-[62px] sm:gap-2 sm:pr-[15px] sm:pl-6'>
          <Megaphone className='text-primary size-5 shrink-0' aria-hidden />
          <DialogTitle className='truncate text-sm font-semibold'>
            {t('Platform announcements')}
          </DialogTitle>
          {!listing && item.publishDate && (
            <time className='text-muted-foreground ml-1 hidden border-l pl-3 text-xs min-[400px]:block'>
              {date.format(new Date(item.publishDate))}
            </time>
          )}
          {!inTimeline && total > 1 && (
            <>
              <span
                className='announcement-progress relative ml-auto flex gap-1'
                aria-hidden
              >
                {props.queue.map((entry) => (
                  <i
                    key={announcementKey(entry)}
                    className='bg-foreground/15 h-1 w-[15px] rounded-full'
                  />
                ))}
                <span
                  className='bg-primary absolute h-1 w-[15px] rounded-full motion-safe:transition-transform motion-safe:duration-240 motion-safe:ease-out'
                  style={{ transform: `translateX(${cursor * 19}px)` }}
                />
              </span>
              <span
                className='text-muted-foreground shrink-0 text-xs tabular-nums'
                aria-live='polite'
              >
                {cursor + 1} / {total}
              </span>
            </>
          )}
          <DialogClose
            render={
              <Button
                type='button'
                variant='ghost'
                size='icon'
                aria-label={t('Close')}
                className={cn(
                  'text-muted-foreground size-11 sm:size-9',
                  (total === 1 || inTimeline) && 'ml-auto'
                )}
              />
            }
          >
            <X aria-hidden />
          </DialogClose>
        </div>
        <div
          ref={scroller}
          className={cn(
            'min-h-0 overscroll-contain px-3.5 pb-5 sm:px-6 sm:pb-[23px]',
            inTimeline ? 'overflow-y-auto' : 'flex flex-col'
          )}
        >
          {listing && (
            <div>
              <h3 className='mb-2 text-lg font-semibold'>
                {t('All announcements')}
              </h3>
              {props.items.map((entry) => {
                const key = announcementKey(entry)
                const read = props.receipts[key]?.read
                return (
                  <button
                    key={key}
                    type='button'
                    className='hover:bg-muted focus-visible:ring-ring flex min-h-12 w-full items-center gap-3 border-b py-3 text-left text-sm focus-visible:ring-2 focus-visible:ring-inset'
                    onClick={() => {
                      props.record([entry], { read: true })
                      setTimeline(entry)
                      popup.current?.focus()
                      if (scroller.current) scroller.current.scrollTop = 0
                    }}
                  >
                    {entry.publishDate && (
                      <time className='text-muted-foreground shrink-0 text-xs'>
                        {date.format(new Date(entry.publishDate))}
                      </time>
                    )}
                    <span className='line-clamp-2 min-w-0 flex-1 wrap-anywhere'>
                      {announcementTitle(entry) || t('Announcement')}
                    </span>
                    <span
                      className={cn(
                        'shrink-0 text-xs',
                        read ? 'text-muted-foreground' : 'text-primary'
                      )}
                    >
                      {read ? t('Read') : t('Unread')}
                    </span>
                  </button>
                )
              })}
            </div>
          )}
          {detail && (
            <div className='space-y-[18px]'>
              <AnnouncementPage item={detail} />
            </div>
          )}
          {!inTimeline && (
            <div
              className={cn(
                'announcement-pages grid min-h-0 min-w-0 grid-cols-1 grid-rows-1',
                crossfade && 'with-gallery'
              )}
              aria-live='polite'
            >
              {props.queue.map((entry, i) => (
                <article
                  key={announcementKey(entry)}
                  aria-hidden={i !== cursor}
                  inert={i !== cursor}
                  className={cn(
                    'col-start-1 row-start-1 min-h-0 min-w-0 space-y-[18px] overflow-y-auto overscroll-contain',
                    i !== cursor && 'invisible',
                    transition && i === previous && 'leaving',
                    transition && i === cursor && 'entering'
                  )}
                >
                  <AnnouncementPage item={entry} />
                </article>
              ))}
            </div>
          )}
        </div>
        <div className='bg-muted flex shrink-0 flex-wrap items-center justify-end gap-1 border-t px-3.5 py-3 sm:gap-2 sm:px-6 sm:py-[15px]'>
          <Button
            type='button'
            variant='ghost'
            onClick={toggleList}
            className='text-muted-foreground mr-auto -ml-2 h-11 rounded-[9px] px-2 text-[13px] sm:h-[38px]'
          >
            {inTimeline && <ChevronLeft aria-hidden />}
            {listing ? t('Back to reading') : t('All announcements')}
          </Button>
          {!inTimeline && (
            <>
              <Button
                type='button'
                variant='ghost'
                className='h-11 rounded-[9px] px-2 text-[13px] text-(--announcement-subtle) sm:h-[38px] sm:px-3 sm:text-sm'
                onClick={() => close(true)}
              >
                {t('Remind me later')}
              </Button>
              <Button
                type='button'
                onClick={advance}
                className='announcement-advance group h-11 min-w-[94px] rounded-[9px] px-2 text-[13px] sm:h-[38px] sm:min-w-[118px] sm:px-4 sm:text-sm'
              >
                {last ? t('Got it!') : t('Next announcement')}
                {last ? (
                  <Check aria-hidden />
                ) : (
                  <ArrowRight
                    aria-hidden
                    className='motion-safe:transition-transform motion-safe:group-hover:translate-x-0.5'
                  />
                )}
              </Button>
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}

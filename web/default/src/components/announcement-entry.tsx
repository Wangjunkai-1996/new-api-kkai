import {
  Check,
  ChevronDown,
  CircleAlert,
  Clock3,
  Megaphone,
  TriangleAlert,
} from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { AnnouncementImages } from '@/components/announcement-images'
import { RichContent } from '@/components/rich-content'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { toIntlLocale } from '@/i18n/languages'
import dayjs from '@/lib/dayjs'
import { formatTimestampRelative } from '@/lib/format'
import { formatDateTimeObject } from '@/lib/time'
import { cn } from '@/lib/utils'

export interface AnnouncementItem {
  id?: number | string
  readKey?: string
  popupUntil?: number
  title?: string
  link?: string
  type?: string
  content?: string
  extra?: string
  images?: string[]
  publishDate?: string | Date
}

function TimelineMarker({ type }: { type?: string }) {
  const { t } = useTranslation()
  const markers = {
    default: { icon: Megaphone, tone: 'neutral', label: t('Notice') },
    ongoing: { icon: Clock3, tone: 'info', label: t('Ongoing') },
    success: { icon: Check, tone: 'success', label: t('Success') },
    warning: { icon: TriangleAlert, tone: 'warning', label: t('Warning') },
    error: { icon: CircleAlert, tone: 'destructive', label: t('Error') },
  } as const
  const marker =
    type && Object.hasOwn(markers, type)
      ? markers[type as keyof typeof markers]
      : markers.default
  return (
    <IconBadge
      tone={marker.tone}
      size='md'
      className='rounded-full'
      decorative={false}
    >
      <marker.icon aria-hidden />
      <span className='sr-only'>{marker.label}</span>
    </IconBadge>
  )
}

export function AnnouncementEntry({ item }: { item: AnnouncementItem }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const date = item.publishDate ? dayjs(item.publishDate) : null
  const [now] = useState(() => dayjs())
  const bodyId = useId()
  const timestamp = useRef<HTMLTimeElement>(null)
  const text = useRef<HTMLDivElement>(null)
  const [expanded, setExpanded] = useState(false)
  const [overflow, setOverflow] = useState(false)

  useEffect(() => {
    const node = text.current
    if (!node) return
    const observer = new ResizeObserver(() => {
      const line = Number.parseFloat(getComputedStyle(node).lineHeight)
      setOverflow(node.scrollHeight > line * 5 + 1)
    })
    observer.observe(node)
    return () => observer.disconnect()
  }, [])

  let dayLabel = ''
  if (date?.isValid()) {
    const days = date.startOf('day').diff(now.startOf('day'), 'day')
    dayLabel =
      days === 0 || days === -1
        ? new Intl.RelativeTimeFormat(locale, { numeric: 'auto' }).format(
            days,
            'day'
          )
        : date.toDate().toLocaleDateString(locale, {
            year: date.year() !== now.year() ? 'numeric' : undefined,
            month: 'short',
            day: 'numeric',
          })
  }

  return (
    <article className='flex gap-3'>
      <TimelineMarker type={item.type} />
      <div className='flex min-w-0 flex-1 flex-col gap-2.5'>
        {date?.isValid() && (
          <time
            ref={timestamp}
            dateTime={date.toISOString()}
            title={formatDateTimeObject(date.toDate())}
            className='flex min-h-8 flex-wrap items-center gap-x-2 tabular-nums'
          >
            <span className='text-[13px] font-semibold'>{dayLabel}</span>
            <span className='text-muted-foreground text-[13px]'>
              {date.format('HH:mm')}
            </span>
            <span className='text-muted-foreground ml-auto text-xs'>
              {Math.abs(now.diff(date, 'second')) < 60
                ? t('Just now')
                : formatTimestampRelative(
                    date.valueOf(),
                    'milliseconds',
                    locale
                  )}
            </span>
          </time>
        )}
        {item.title && (
          <h4 className='text-sm font-semibold wrap-anywhere'>{item.title}</h4>
        )}
        <div>
          <div
            className={cn(
              'overflow-hidden',
              overflow && !expanded && 'max-h-30 mask-b-from-80%'
            )}
            onFocusCapture={() => setExpanded(true)}
          >
            <div id={bodyId} ref={text} className='flow-root text-sm leading-6'>
              <RichContent
                breaks
                content={item.content || ''}
                className='text-foreground/90 [&_strong]:text-foreground text-sm text-pretty [&_img]:max-h-52 [&_img]:object-contain [&_p]:leading-6 [&>p:first-child:has(br)]:first-line:font-semibold'
              />
            </div>
          </div>
          {overflow && (
            <Button
              type='button'
              variant='ghost'
              size='sm'
              aria-expanded={expanded}
              aria-controls={bodyId}
              className='mt-1 -ml-2 text-xs'
              onClick={() => {
                if (expanded) {
                  timestamp.current?.scrollIntoView({ block: 'nearest' })
                }
                setExpanded(!expanded)
              }}
            >
              {expanded ? t('Collapse') : t('Read more')}
              <ChevronDown
                aria-hidden
                className={cn(
                  'motion-safe:transition-transform',
                  expanded && 'rotate-180'
                )}
              />
            </Button>
          )}
        </div>
        <AnnouncementImages images={item.images} />
        {item.extra && (
          <RichContent
            breaks
            content={item.extra}
            className='text-muted-foreground text-xs'
          />
        )}
      </div>
    </article>
  )
}

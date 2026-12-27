import { ExternalLink, ImageOff, Maximize2, X } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  type CarouselApi,
  Carousel,
  CarouselContent,
  CarouselItem,
  CarouselNext,
  CarouselPrevious,
} from '@/components/ui/carousel'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
import {
  announcementImageUrl,
  maxAnnouncementImages,
} from '@/lib/announcement-images'
import { cn } from '@/lib/utils'

function AnnouncementPhoto(props: {
  src: string
  alt: string
  className: string
}) {
  const { t } = useTranslation()
  const [failed, setFailed] = useState(false)
  if (failed) {
    return (
      <span className='text-muted-foreground flex min-h-20 items-center justify-center gap-1.5 text-xs'>
        <ImageOff className='size-4' aria-hidden />
        {t('Image unavailable')}
      </span>
    )
  }
  return <img {...props} loading='lazy' onError={() => setFailed(true)} />
}

export function AnnouncementImages(props: {
  images?: string[]
  cover?: boolean
  onRemove?: (index: number) => void
  disabled?: boolean
}) {
  const { t } = useTranslation()
  const [start, setStart] = useState(0)
  const [current, setCurrent] = useState(0)
  const [api, setApi] = useState<CarouselApi>()

  useEffect(() => {
    if (!api) return
    const update = () => setCurrent(api.selectedScrollSnap())
    api.on('select', update)
    return () => {
      api.off('select', update)
    }
  }, [api])

  if (!Array.isArray(props.images) || !props.images.length) return null
  const editing = Boolean(props.onRemove)
  const images = props.images
    .slice(0, maxAnnouncementImages)
    .flatMap((src, index, all) => {
      if (typeof src !== 'string' || !announcementImageUrl.test(src)) return []
      const occurrence = all.slice(0, index).filter((url) => url === src).length
      return [
        {
          src,
          index,
          key: `${src}-${occurrence}`,
          alt: t('Announcement image {{position}}', { position: index + 1 }),
        },
      ]
    })
  if (!images.length) return null
  const single = images.length === 1 && !editing && !props.cover

  return (
    <Dialog>
      <div
        className={cn(
          'flex gap-2',
          editing && 'flex-wrap',
          props.cover && 'announcement-cover'
        )}
      >
        {images.map((image, position) => (
          <div
            key={image.key}
            className={cn(
              'relative min-w-0',
              editing ? 'size-20 max-[360px]:size-16' : 'flex-1'
            )}
          >
            <DialogTrigger
              type='button'
              onClick={() => {
                setStart(position)
                setCurrent(position)
              }}
              className={cn(
                'group/photo relative block max-w-full cursor-zoom-in overflow-hidden rounded-[12px] bg-muted outline-none focus-visible:ring-2 focus-visible:ring-ring',
                !single && 'w-full'
              )}
            >
              <AnnouncementPhoto
                src={image.src}
                alt={image.alt}
                className={cn(
                  'motion-safe:transition-transform motion-safe:duration-200 motion-safe:group-hover/photo:scale-[1.03]',
                  single ? 'max-h-48' : 'aspect-[4/3] w-full object-cover',
                  props.cover && 'h-[clamp(7rem,32vw,10.375rem)] aspect-auto',
                  editing && 'aspect-square'
                )}
              />
              {!editing && (
                <span
                  className={cn(
                    'absolute right-2 bottom-2 rounded-full bg-black/60 p-1.5 text-white opacity-0 motion-safe:transition-opacity group-hover/photo:opacity-100 group-focus-visible/photo:opacity-100',
                    single && '[@media(hover:none)]:opacity-100',
                    props.cover &&
                      'right-2.5 bottom-2.5 bg-slate-950/50 p-2 opacity-100'
                  )}
                >
                  <Maximize2 aria-hidden className='size-3.5' />
                </span>
              )}
            </DialogTrigger>
            {props.onRemove && (
              <Button
                type='button'
                size='icon-sm'
                variant='secondary'
                className='absolute top-1 right-1 rounded-full bg-black/65 text-white hover:bg-black/85'
                disabled={props.disabled}
                aria-label={t('Remove image {{position}}', {
                  position: image.index + 1,
                })}
                onClick={() => props.onRemove?.(image.index)}
              >
                <X aria-hidden />
              </Button>
            )}
          </div>
        ))}
      </div>
      <DialogContent
        showCloseButton={false}
        className='gap-2 p-3 sm:max-w-4xl'
        onKeyDown={(event) => {
          if (event.defaultPrevented) return
          if (event.key === 'ArrowRight') api?.scrollNext()
          if (event.key === 'ArrowLeft') api?.scrollPrev()
        }}
      >
        <div className='flex items-center justify-between gap-2 pl-1'>
          <DialogTitle className='text-sm'>{t('Image Preview')}</DialogTitle>
          <a
            href={images[current]?.src}
            target='_blank'
            rel='noopener noreferrer'
            className='text-muted-foreground hover:text-foreground ml-auto flex items-center gap-1 p-2 text-xs'
          >
            {t('Open in new tab')}{' '}
            <ExternalLink className='size-3.5' aria-hidden />
          </a>
          <DialogClose
            render={
              <Button
                type='button'
                variant='ghost'
                size='icon'
                aria-label={t('Close')}
              />
            }
          >
            <X aria-hidden />
          </DialogClose>
        </div>
        <Carousel
          opts={{
            startIndex: start,
            watchDrag: images.length > 1,
            breakpoints: {
              '(prefers-reduced-motion: reduce)': { duration: 0 },
            },
          }}
          setApi={setApi}
          className='min-w-0'
          aria-label={t('Image Preview')}
        >
          <CarouselContent>
            {images.map((image) => (
              <CarouselItem
                key={image.key}
                className='flex touch-pan-y items-center justify-center'
              >
                <AnnouncementPhoto
                  src={image.src}
                  alt={image.alt}
                  className='max-h-[min(74dvh,calc(100dvh-10rem))] rounded-lg object-contain'
                />
              </CarouselItem>
            ))}
          </CarouselContent>
          {images.length > 1 && (
            <div className='flex items-center justify-center gap-4 pt-3'>
              <CarouselPrevious
                size='icon-lg'
                className='static translate-y-0'
                aria-label={t('Previous image')}
              />
              <span className='text-sm tabular-nums' aria-live='polite'>
                {current + 1} / {images.length}
              </span>
              <CarouselNext
                size='icon-lg'
                className='static translate-y-0'
                aria-label={t('Next image')}
              />
            </div>
          )}
        </Carousel>
      </DialogContent>
    </Dialog>
  )
}

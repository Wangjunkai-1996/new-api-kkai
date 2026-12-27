import { useMutation } from '@tanstack/react-query'
import { Eye, ImagePlus, LoaderCircle, Pencil } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useController, useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  AnnouncementEntry,
  type AnnouncementItem,
} from '@/components/announcement-entry'
import { AnnouncementImages } from '@/components/announcement-images'
import { RichContent } from '@/components/rich-content'
import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Textarea } from '@/components/ui/textarea'
import { maxAnnouncementImages } from '@/lib/announcement-images'
import { cn } from '@/lib/utils'

import { uploadAnnouncementImage } from '../api'

type Draft = AnnouncementItem & { content: string; images: string[] }

export function AnnouncementComposer(props: {
  timeline?: boolean
  onBusy: (busy: boolean) => void
  disabled?: boolean
}) {
  const { t } = useTranslation()
  const { control } = useFormContext<Draft>()
  const { field: images } = useController({ control, name: 'images' })
  const [preview, setPreview] = useState(false)
  const [dragging, setDragging] = useState(false)
  const [error, setError] = useState('')
  const input = useRef<HTMLInputElement>(null)
  const active = useRef<AbortController | null>(null)
  const { onBusy } = props
  useEffect(
    () => () => {
      active.current?.abort()
      onBusy(false)
    },
    [onBusy]
  )

  const upload = useMutation({
    mutationFn: ({ files, signal }: { files: File[]; signal: AbortSignal }) =>
      Promise.allSettled(
        files.map((file) => uploadAnnouncementImage({ file, signal }))
      ),
    meta: { errorToast: false },
  })
  const busy = props.disabled || upload.isPending
  const remaining = maxAnnouncementImages - images.value.length

  function addImages(files: FileList) {
    if (busy || active.current || !files.length) return
    if (files.length > remaining) {
      setError(t('Use up to 3 images per announcement.'))
      return
    }
    active.current = new AbortController()
    setError('')
    onBusy(true)
    upload.mutate(
      { files: [...files], signal: active.current.signal },
      {
        onSuccess: (results) => {
          const next = [...images.value]
          const errors = new Set<string>()
          for (const result of results) {
            if (result.status === 'fulfilled') next.push(result.value)
            else errors.add(result.reason.message)
          }
          setError([...errors].join(' '))
          images.onChange(next)
        },
        onSettled: () => {
          active.current = null
          onBusy(false)
        },
      }
    )
  }

  return (
    <FormField
      control={control}
      name='content'
      render={({ field }) => (
        <FormItem data-settings-form-span='full' className='min-w-0'>
          <div className='flex items-center justify-between gap-2'>
            <FormLabel>
              {props.timeline ? t('Content') : t('Announcement content')}
            </FormLabel>
            <Button
              variant='ghost'
              type='button'
              size='sm'
              aria-pressed={preview}
              disabled={
                !preview && (busy || (!field.value && !images.value.length))
              }
              onClick={() => setPreview(!preview)}
            >
              {preview ? <Pencil aria-hidden /> : <Eye aria-hidden />}
              {preview ? t('Edit') : t('Preview')}
            </Button>
          </div>
          <div
            className={cn(
              'rounded-xl border border-input transition-colors has-[textarea:focus]:border-ring has-[textarea:focus]:ring-2 has-[textarea:focus]:ring-ring/20',
              dragging && 'bg-primary/5 border-primary ring-2 ring-primary/20'
            )}
            onDragOver={(event) => {
              if (!event.dataTransfer.types.includes('Files')) return
              event.preventDefault()
              if (!busy && !preview) setDragging(true)
            }}
            onDragLeave={(event) => {
              if (
                !(event.relatedTarget instanceof Node) ||
                !event.currentTarget.contains(event.relatedTarget)
              ) {
                setDragging(false)
              }
            }}
            onDrop={(event) => {
              if (!event.dataTransfer.files.length) return
              event.preventDefault()
              setDragging(false)
              if (!preview) addImages(event.dataTransfer.files)
            }}
            onPaste={(event) => {
              if (preview || !event.clipboardData.files.length) return
              event.preventDefault()
              addImages(event.clipboardData.files)
            }}
          >
            {preview ? (
              <DraftPreview timeline={props.timeline} />
            ) : (
              <>
                <FormControl>
                  <Textarea
                    placeholder={
                      props.timeline
                        ? t(
                            'Enter announcement content (supports Markdown/HTML)'
                          )
                        : t('Planned maintenance on Friday at 22:00 UTC...')
                    }
                    className={cn(
                      'resize-none border-0 bg-transparent p-3 leading-6 shadow-none focus-visible:ring-0 dark:bg-transparent',
                      props.timeline ? 'min-h-28' : 'min-h-44'
                    )}
                    disabled={props.disabled}
                    {...field}
                  />
                </FormControl>
                {images.value.length > 0 && (
                  <div className='px-3 pb-3'>
                    <AnnouncementImages
                      images={images.value}
                      disabled={busy}
                      onRemove={(index) => {
                        setError('')
                        images.onChange(
                          images.value.filter((_, i) => i !== index)
                        )
                      }}
                    />
                  </div>
                )}
                <div className='text-muted-foreground flex flex-wrap items-center gap-1 border-t px-1.5 py-1.5 text-xs'>
                  <input
                    type='file'
                    aria-label={t('Upload image')}
                    multiple
                    hidden
                    ref={input}
                    accept='image/jpeg,image/png,image/webp'
                    disabled={busy || !remaining}
                    onChange={(event) => {
                      if (event.target.files) addImages(event.target.files)
                      event.target.value = ''
                    }}
                  />
                  <Button
                    type='button'
                    variant='ghost'
                    disabled={busy || !remaining}
                    onClick={() => input.current?.click()}
                    className='text-foreground'
                  >
                    {upload.isPending ? (
                      <LoaderCircle
                        aria-hidden
                        className='motion-safe:animate-spin'
                      />
                    ) : (
                      <ImagePlus aria-hidden />
                    )}
                    {upload.isPending ? t('Uploading…') : t('Upload image')}
                  </Button>
                  <span className='tabular-nums'>
                    {images.value.length}/{maxAnnouncementImages}
                  </span>
                  {remaining > 0 && (
                    <span className='ml-2 hidden sm:inline'>
                      {t('Drop or paste images')}
                    </span>
                  )}
                  {props.timeline && (
                    <span
                      className={cn(
                        'ml-auto px-2 tabular-nums',
                        field.value.length > 500 && 'text-destructive'
                      )}
                    >
                      {field.value.length} / 500
                    </span>
                  )}
                </div>
              </>
            )}
          </div>
          {error && (
            <p role='alert' className='text-destructive text-sm'>
              {error}
            </p>
          )}
          <FormMessage />
          {!preview && (
            <p className='text-muted-foreground text-xs text-pretty'>
              {t('Public images · JPEG, PNG or WebP · up to 5 MiB each')}
            </p>
          )}
        </FormItem>
      )}
    />
  )
}

function DraftPreview(props: { timeline?: boolean }) {
  const draft = useWatch<Draft>()
  return (
    <div className='mx-auto max-h-80 max-w-md space-y-3 overflow-y-auto p-4'>
      {props.timeline ? (
        <AnnouncementEntry item={draft} />
      ) : (
        <>
          {draft.content && <RichContent breaks content={draft.content} />}
          <AnnouncementImages images={draft.images} />
        </>
      )}
    </div>
  )
}

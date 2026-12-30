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
import { ArrowDown, ArrowUp, Check, ImagePlus, Trash2 } from 'lucide-react'
import { motion, useReducedMotion } from 'motion/react'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { toIntlLocale } from '@/i18n/languages'
import { cn } from '@/lib/utils'

import type { ImageDirectReferenceRow } from '../hooks/use-image-direct-references'
import type { ImageReferencesController } from '../hooks/use-image-references'
import { imageFormatLabel } from '../image-generation-error'

const REFERENCE_FILE_TYPES = 'image/jpeg,image/png,image/webp'

function ImageReferencePreview(props: { file: File; alt: string }) {
  const [previewUrl, setPreviewUrl] = useState<string | null>(null)

  useEffect(() => {
    const url = URL.createObjectURL(props.file)
    // oxlint-disable-next-line react/set-state-in-effect -- Synchronize a browser object URL and revoke it when the file changes.
    setPreviewUrl(url)
    return () => URL.revokeObjectURL(url)
  }, [props.file])

  if (!previewUrl) return null
  return (
    <img src={previewUrl} alt={props.alt} className='size-full object-cover' />
  )
}

function ImageReferenceStatus(props: {
  upload?: ImageDirectReferenceRow
  directUpload: boolean
  pending: boolean
  fileId: string
  fileName: string
  disabled: boolean
  onRetry: () => void
  onReplace: () => void
}) {
  const { t } = useTranslation()
  const upload = props.upload
  let label = t('Preparing')
  let recovery: { label: string; action: () => void } | undefined
  let progress: number | undefined
  if (!props.directUpload && !props.pending) {
    label = t('Added · uploads on submit')
  } else if (upload?.phase === 'uploading') {
    label = t('Uploading')
    if (upload.progress !== undefined && upload.progress > 0) {
      progress = Math.min(100, Math.floor(upload.progress))
    }
  } else if (upload?.phase === 'validating') {
    label = t('Uploaded · checking image')
  } else if (upload?.phase === 'ready') {
    label = t('Reference ready')
  } else if (upload?.error === 'validation_failed') {
    const detail = upload.imageError
    if (
      detail?.reason === 'reference_mime_mismatch' &&
      detail.params?.declared &&
      detail.params.detected
    ) {
      label = t(
        'Marked as {{declared}}, detected as {{detected}}. Export as JPG or PNG.',
        {
          declared: imageFormatLabel(detail.params.declared),
          detected: imageFormatLabel(detail.params.detected),
        }
      )
    } else if (detail?.reason === 'reference_format_unsupported') {
      label = detail.params?.detected
        ? t('{{format}} is not supported. Export as JPG or PNG.', {
            format: imageFormatLabel(detail.params.detected),
          })
        : t('Unrecognized image format. Export as JPG or PNG.')
    } else {
      label = t('Image could not be validated')
    }
  } else if (upload?.error === 'image_dimensions_invalid') {
    label = t('Cannot read image dimensions. Export a new copy as JPG or PNG.')
  } else if (upload?.error === 'image_pixel_limit') {
    label = t('Too many pixels. Reduce the image width or height.')
  } else if (upload?.error === 'image_size_limit') {
    label = t('File too large. Compress the image before uploading.')
  } else if (upload?.error === 'image_content_mismatch') {
    label = t('The uploaded data does not match the original file.')
  } else if (upload?.error === 'invalid_upload_parts') {
    label = t('Parts of the upload are missing or inconsistent.')
  } else if (upload?.error === 'image_read_failed') {
    label = t('The server could not read the uploaded file.')
  } else if (upload?.error === 'image_validation_unavailable') {
    label = t('Image checks are temporarily unavailable. Try again later.')
  } else if (upload?.error === 'expired') {
    label = t('Upload expired')
  } else if (upload?.phase === 'delayed' || upload?.action === 'check') {
    label = t('Image check is taking longer')
  } else if (upload?.error === 'unavailable') {
    label = t('Reference image is unavailable')
  } else if (upload?.error === 'capacity') {
    label = t('Reference upload limit reached. Try again later.')
  } else if (upload?.phase === 'failed') {
    label = t('Upload interrupted')
  }
  if (upload?.action === 'replace') {
    recovery = { label: t('Replace image'), action: props.onReplace }
  } else if (upload?.action === 'restart') {
    recovery = { label: t('Restart upload'), action: props.onRetry }
  } else if (upload?.action === 'check') {
    recovery = { label: t('Check again'), action: props.onRetry }
  } else if (upload?.action === 'resume') {
    recovery = {
      label:
        upload.error === 'capacity' ? t('Retry upload') : t('Continue upload'),
      action: props.onRetry,
    }
  }

  return (
    <>
      <div className='image-reference-status text-muted-foreground text-xs wrap-anywhere'>
        <span
          className={cn(
            'image-reference-phase',
            upload?.phase === 'ready' && 'is-ready',
            upload?.phase === 'failed' && 'is-failed'
          )}
          role='status'
        >
          <span className='sr-only'>{props.fileName} · </span>
          {upload?.phase === 'ready' && <Check aria-hidden='true' />}
          {label}
        </span>
        {progress !== undefined && (
          <span aria-hidden='true'> · {progress}%</span>
        )}
      </div>
      {progress !== undefined && (
        <progress
          className='image-reference-progress block h-1 w-full'
          max={100}
          value={progress}
          aria-labelledby={props.fileId}
        />
      )}
      {recovery && (
        <Button
          className='image-reference-recovery h-auto px-0 text-xs'
          variant='link'
          type='button'
          onClick={recovery.action}
          aria-describedby={props.fileId}
          disabled={props.disabled}
        >
          {recovery.label}
        </Button>
      )}
    </>
  )
}

export function ImageReferenceField(props: {
  controller: ImageReferencesController
  maxReferenceImages: number
  maxReferenceBytes?: number
  maxReferenceTotalBytes?: number
  uploadRows?: ReadonlyMap<number, ImageDirectReferenceRow>
  onRetryUpload?: (id: number) => void
  disabled: boolean
  submissionErrorId?: string
  errorPosition?: number
}) {
  const { t, i18n } = useTranslation()
  const reduceMotion = useReducedMotion()
  const inputId = 'image-studio-reference-images'
  const errorId = `${inputId}-error`
  const limitsId = `${inputId}-limits`
  const addInputRef = useRef<HTMLInputElement>(null)
  const replaceInputRef = useRef<HTMLInputElement>(null)
  const replacementIdRef = useRef<number | null>(null)
  const nextFocusRef = useRef<{ id?: number } | null>(null)
  const listRef = useRef<HTMLUListElement>(null)
  const fileRows = props.controller.rows
  const atLimit = fileRows.length >= props.maxReferenceImages
  const addedCount =
    fileRows.length > props.maxReferenceImages
      ? props.controller.files.length
      : fileRows.length
  const inputDisabled = props.disabled || atLimit
  let addLabel = t('imageStudio.addReferenceImages')
  if (atLimit) addLabel = t('Reference image limit reached')
  else if (fileRows.length > 0) addLabel = t('Add more reference images')
  const readyCount = props.uploadRows
    ? fileRows.filter((row) => props.uploadRows?.get(row.id)?.phase === 'ready')
        .length
    : undefined
  let limitsLabel = t('JPG, PNG or WebP')
  if (props.maxReferenceBytes && props.maxReferenceTotalBytes) {
    const sizeFormatter = new Intl.NumberFormat(toIntlLocale(i18n.language), {
      style: 'unit',
      unit: 'megabyte',
      maximumFractionDigits: 2,
    })
    limitsLabel = t(
      'JPG, PNG or WebP · {{single}} per image · {{total}} total',
      {
        single: sizeFormatter.format(props.maxReferenceBytes / (1024 * 1024)),
        total: sizeFormatter.format(
          props.maxReferenceTotalBytes / (1024 * 1024)
        ),
      }
    )
  }

  useLayoutEffect(() => {
    const next = nextFocusRef.current
    if (!next) return
    nextFocusRef.current = null
    const nextButton = listRef.current?.querySelector<HTMLButtonElement>(
      `[data-reference-remove="${next.id}"]`
    )
    const focusTarget = nextButton ?? addInputRef.current
    focusTarget?.focus()
  }, [fileRows])

  return (
    <div className='space-y-2'>
      <div className='flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1'>
        <Label htmlFor={inputId}>{t('imageStudio.referenceImages')}</Label>
        <div className='image-reference-count text-muted-foreground flex flex-wrap items-baseline gap-x-1.5 text-xs tabular-nums'>
          <span>
            {t('Added {{count}} / {{max}}', {
              count: addedCount,
              max: props.maxReferenceImages,
            })}
          </span>
          {readyCount !== undefined && fileRows.length > 0 && (
            <>
              <span aria-hidden='true'>·</span>
              <span>{t('{{count}} ready to use', { count: readyCount })}</span>
            </>
          )}
        </div>
      </div>
      {fileRows.length > 0 && (
        <ul ref={listRef} className='space-y-2'>
          {fileRows.map((row, index) => (
            <motion.li
              key={row.id}
              layout={reduceMotion ? false : 'position'}
              initial={reduceMotion ? false : { opacity: 0, y: 6 }}
              animate={{ opacity: 1, y: 0 }}
              transition={{ duration: reduceMotion ? 0 : 0.2 }}
              className='image-reference-row flex min-w-0 items-center gap-2 rounded-md border p-2'
            >
              <div className='bg-muted relative size-[42px] shrink-0 overflow-hidden rounded-sm'>
                <ImageReferencePreview
                  file={row.file}
                  alt={t('imageStudio.referencePreviewPosition', {
                    position: index + 1,
                  })}
                />
                <span className='bg-background/85 absolute start-1 top-1 min-w-5 rounded-sm px-1 text-center text-[11px] font-medium tabular-nums'>
                  {index + 1}
                </span>
              </div>
              <div className='min-w-0 flex-1'>
                <span
                  id={`${inputId}-name-${row.id}`}
                  className='image-reference-filename block truncate text-sm'
                  title={row.file.name}
                >
                  {row.file.name}
                </span>
                <ImageReferenceStatus
                  upload={props.uploadRows?.get(row.id)}
                  directUpload={props.uploadRows !== undefined}
                  pending={row.pending}
                  fileId={`${inputId}-name-${row.id}`}
                  fileName={row.file.name}
                  disabled={props.disabled}
                  onRetry={() => props.onRetryUpload?.(row.id)}
                  onReplace={() => {
                    replacementIdRef.current = row.id
                    replaceInputRef.current?.click()
                  }}
                />
              </div>
              <div className='flex shrink-0 items-center gap-0.5'>
                <Button
                  type='button'
                  size='icon-sm'
                  variant='ghost'
                  disabled={props.disabled || index === 0}
                  onClick={() => props.controller.moveRow(row.id, -1)}
                  aria-label={t('imageStudio.moveReferenceUp', {
                    position: index + 1,
                  })}
                  title={t('imageStudio.moveReferenceUp', {
                    position: index + 1,
                  })}
                >
                  <ArrowUp aria-hidden='true' />
                </Button>
                <Button
                  type='button'
                  size='icon-sm'
                  variant='ghost'
                  disabled={props.disabled || index === fileRows.length - 1}
                  onClick={() => props.controller.moveRow(row.id, 1)}
                  aria-label={t('imageStudio.moveReferenceDown', {
                    position: index + 1,
                  })}
                  title={t('imageStudio.moveReferenceDown', {
                    position: index + 1,
                  })}
                >
                  <ArrowDown aria-hidden='true' />
                </Button>
                <Button
                  type='button'
                  size='icon-sm'
                  variant='ghost'
                  disabled={props.disabled}
                  data-reference-remove={row.id}
                  onClick={() => {
                    nextFocusRef.current = {
                      id: (fileRows[index + 1] ?? fileRows[index - 1])?.id,
                    }
                    props.controller.removeRow(row.id)
                  }}
                  aria-describedby={
                    props.errorPosition === index + 1
                      ? props.submissionErrorId
                      : undefined
                  }
                  aria-label={t('imageStudio.removeReferenceImage', {
                    position: index + 1,
                  })}
                  title={t('imageStudio.removeReferenceImage', {
                    position: index + 1,
                  })}
                >
                  <Trash2 aria-hidden='true' />
                </Button>
              </div>
            </motion.li>
          ))}
        </ul>
      )}
      <label
        htmlFor={inputId}
        className={cn(
          'hover:bg-muted/50 focus-within:border-ring focus-within:ring-ring/50 relative flex min-h-24 cursor-pointer items-center justify-center overflow-hidden rounded-md border border-dashed transition-colors focus-within:ring-[3px]',
          inputDisabled && 'cursor-not-allowed opacity-60'
        )}
        aria-disabled={inputDisabled}
      >
        <span className='text-muted-foreground flex flex-col items-center gap-2 p-4 text-sm'>
          <ImagePlus aria-hidden='true' />
          {addLabel}
        </span>
        <input
          ref={addInputRef}
          id={inputId}
          type='file'
          className='sr-only'
          accept={REFERENCE_FILE_TYPES}
          multiple
          disabled={inputDisabled}
          aria-describedby={
            [
              limitsId,
              props.controller.error && errorId,
              props.submissionErrorId,
            ]
              .filter(Boolean)
              .join(' ') || undefined
          }
          onChange={(event) => {
            const files = [...(event.target.files ?? [])]
            event.target.value = ''
            if (files.length > 0) void props.controller.select(files)
          }}
        />
      </label>
      <p
        id={limitsId}
        className='image-reference-count text-muted-foreground text-xs'
      >
        {limitsLabel}
      </p>
      <input
        ref={replaceInputRef}
        type='file'
        className='hidden'
        accept={REFERENCE_FILE_TYPES}
        disabled={props.disabled}
        onChange={(event) => {
          const file = event.target.files?.[0]
          const id = replacementIdRef.current
          event.target.value = ''
          replacementIdRef.current = null
          if (file && id !== null) void props.controller.replaceAt(id, [file])
        }}
      />
      {props.controller.error && (
        <p id={errorId} className='text-destructive text-sm' role='alert'>
          {props.controller.error}
        </p>
      )}
    </div>
  )
}

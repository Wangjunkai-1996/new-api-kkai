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

import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import { usePrivateImage } from './use-private-image'

export function PrivateImage(props: {
  path: string
  label: string
  auditToken?: string
  onReady?: (token?: string) => void
  onError?: () => void
  onForbidden?: () => void
}) {
  const { t } = useTranslation()
  const image = usePrivateImage(props.path, props.onForbidden, props.auditToken)
  const [failed, setFailed] = useState(false)
  const [zoom, setZoom] = useState(1)
  if (image.failed || failed) {
    return <p role='status'>{t('The image is temporarily unavailable.')}</p>
  }
  if (!image.url) return <p role='status'>{t('Loading...')}</p>
  return (
    <Dialog onOpenChange={() => setZoom(1)}>
      <DialogTrigger
        className='grid w-full gap-2 rounded-md border p-2 text-sm'
        aria-label={t('Enlarge screenshot')}
      >
        <img
          src={image.url}
          alt={props.label}
          draggable={false}
          onLoad={() => props.onReady?.(image.previewToken)}
          onError={() => {
            setFailed(true)
            props.onError?.()
          }}
          className='mx-auto max-h-56 max-w-full object-contain'
        />
        <span className='underline'>{t('Enlarge screenshot')}</span>
      </DialogTrigger>
      <DialogContent className='min-w-0 sm:max-w-3xl'>
        <DialogTitle>{props.label}</DialogTitle>
        <div className='flex flex-wrap gap-2'>
          <Button
            variant='outline'
            size='sm'
            disabled={zoom >= 4}
            onClick={() => setZoom(zoom + 0.5)}
          >
            {t('Zoom in')}
          </Button>
          <Button
            variant='outline'
            size='sm'
            disabled={zoom <= 1}
            onClick={() => setZoom(zoom - 0.5)}
          >
            {t('Zoom out')}
          </Button>
          <Button variant='outline' size='sm' onClick={() => setZoom(1)}>
            {t('Reset')}
          </Button>
        </div>
        <div
          tabIndex={0}
          role='region'
          aria-label={props.label}
          className='max-h-[70dvh] min-w-0 overflow-auto'
        >
          <img
            src={image.url}
            alt={props.label}
            className='mx-auto max-w-none'
            style={{ width: `${zoom * 100}%` }}
          />
        </div>
      </DialogContent>
    </Dialog>
  )
}

export function ImageInput(props: {
  id: string
  label: string
  disabled?: boolean
  onSelect: (file?: File) => void
}) {
  const { t } = useTranslation()
  const [file, setFile] = useState<File>()
  const [url, setUrl] = useState('')
  const [invalid, setInvalid] = useState(false)
  useEffect(() => {
    if (url) return () => URL.revokeObjectURL(url)
  }, [url])

  const change = (next?: File) => {
    const bad = Boolean(
      next &&
      (!['image/png', 'image/jpeg'].includes(next.type) ||
        !next.size ||
        next.size > 5_000_000)
    )
    const valid = bad ? undefined : next
    setInvalid(bad)
    setFile(valid)
    setUrl(valid ? URL.createObjectURL(valid) : '')
    props.onSelect(valid)
  }

  return (
    <div className='grid min-w-0 gap-2'>
      <Label htmlFor={props.id}>{props.label}</Label>
      <Input
        id={props.id}
        type='file'
        accept='image/png,image/jpeg'
        disabled={props.disabled}
        aria-invalid={invalid}
        aria-describedby={`${props.id}-hint`}
        onChange={(event) => {
          change(event.target.files?.[0])
          event.target.value = ''
        }}
      />
      <p id={`${props.id}-hint`} className='text-muted-foreground text-xs'>
        {t('One PNG or JPEG image, up to 5 MB.')}
      </p>
      {invalid && (
        <p role='alert' className='text-destructive'>
          {t('Choose a readable PNG or JPEG image.')}
        </p>
      )}
      {file && url && (
        <>
          <img
            src={url}
            alt={props.label}
            className='mx-auto max-h-44 max-w-full object-contain'
            onError={() => {
              change()
              setInvalid(true)
            }}
          />
          <Button
            type='button'
            variant='outline'
            disabled={props.disabled}
            onClick={() => change()}
          >
            {t('Remove image')}
          </Button>
        </>
      )}
    </div>
  )
}

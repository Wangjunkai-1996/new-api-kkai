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
import { ImageIcon, Maximize2, RotateCw } from 'lucide-react'
import {
  type CSSProperties,
  type RefObject,
  useCallback,
  useEffectEvent,
  useId,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import type { ImageAsset } from '../types'
import { ImageExposureLayers } from './image-darkroom'

import './creation-image.css'

type PreviewPhase = 'loading' | 'developing' | 'ready' | 'failed'

type CreationImageProps = {
  asset: ImageAsset
  source: string
  prompt: string
  revealed: Set<number>
  eligible?: boolean
  reduced?: boolean
  skipRef?: RefObject<(() => void) | null>
  onOpen?: () => void
  onRetry: () => void
  onDecoded?: (
    source: string,
    width: number,
    height: number,
    firstExposure: boolean
  ) => void
  onDevelopingChange?: (active: boolean) => void
  onPreviewError?: () => void
}

export function CreationImage(props: CreationImageProps) {
  const { t } = useTranslation()
  const filterId = useId()
  const imageRef = useRef<HTMLImageElement>(null)
  const loadAttempt = useRef(0)
  const animateOnDecode = useRef(false)
  const [preview, setPreview] = useState({
    source: props.source,
    phase: 'loading' as PreviewPhase,
    width: 0,
    height: 0,
  })
  const [view, setView] = useState<'fit' | 'actual'>('fit')
  const current = preview.source === props.source
  const developing = current && preview.phase === 'developing' && !props.reduced
  const decoded =
    current && (preview.phase === 'ready' || preview.phase === 'developing')
  const failed = current && preview.phase === 'failed'
  const width = (current && preview.width) || props.asset.width
  const height = (current && preview.height) || props.asset.height
  const ImageSurface = props.onOpen ? 'button' : 'div'

  // A slow decode can outlive a change to the user's motion preference.
  useLayoutEffect(() => {
    animateOnDecode.current = !!props.eligible && !props.reduced
  }, [props.eligible, props.reduced])

  function failPreview() {
    loadAttempt.current++
    setPreview({ source: props.source, phase: 'failed', width: 0, height: 0 })
    props.onPreviewError?.()
  }

  const finish = useCallback(() => {
    setPreview((value) =>
      value.phase === 'developing' ? { ...value, phase: 'ready' } : value
    )
  }, [])
  useImperativeHandle(props.skipRef, () => finish, [finish])
  const reportDeveloping = useEffectEvent((active: boolean) =>
    props.onDevelopingChange?.(active)
  )
  useLayoutEffect(() => {
    if (!developing) return
    reportDeveloping(true)
    return () => reportDeveloping(false)
  }, [developing])
  useLayoutEffect(() => {
    if (preview.phase !== 'developing' || !current) return
    const exposure = imageRef.current
      ?.getAnimations?.()
      .find(
        (animation) =>
          'animationName' in animation &&
          animation.animationName === 'image-darkroom-color-print'
      )
    if (!exposure || props.reduced) {
      finish()
      return
    }
    let active = true
    const finishCurrent = () => {
      if (active) finish()
    }
    // A changed system preference or stylesheet can cancel the exposure mid-frame.
    void exposure.finished.then(finishCurrent, finishCurrent)
    return () => {
      active = false
    }
  }, [current, finish, preview.phase, props.reduced, props.source])

  return (
    <>
      <div
        className='image-create-preview-viewport'
        data-view={view}
        role='region'
        aria-label={t('Image details')}
        tabIndex={view === 'actual' ? 0 : undefined}
      >
        <ImageSurface
          type={props.onOpen ? 'button' : undefined}
          className='image-create-image-open'
          aria-label={props.onOpen ? t('View image details') : undefined}
          disabled={props.onOpen ? !decoded : undefined}
          onClick={
            props.onOpen
              ? () => {
                  finish()
                  props.onOpen?.()
                }
              : undefined
          }
          aria-busy={!decoded && !failed}
        >
          <span
            className='image-darkroom-plate image-create-photo'
            data-developing={developing}
            style={
              {
                '--photo-ratio':
                  width > 0 && height > 0 ? width / height : 16 / 9,
                '--photo-width': width > 0 ? `${width}px` : '100cqw',
              } as CSSProperties
            }
          >
            {developing && (
              <ImageExposureLayers source={props.source} filterId={filterId} />
            )}
            <img
              ref={imageRef}
              src={props.source}
              alt={props.prompt}
              width={width || undefined}
              height={height || undefined}
              decoding='async'
              className='image-create-main-image image-darkroom-print'
              style={{ opacity: decoded ? 1 : 0 }}
              onLoad={async (event) => {
                const image = event.currentTarget
                const attempt = ++loadAttempt.current
                const isCurrent = () =>
                  loadAttempt.current === attempt &&
                  imageRef.current === image &&
                  image.getAttribute('src') === props.source
                try {
                  await image.decode?.()
                } catch {
                  if (isCurrent()) failPreview()
                  return
                }
                if (!isCurrent()) return
                const width = image.naturalWidth || props.asset.width
                const height = image.naturalHeight || props.asset.height
                if (!image.decode && !(width > 0 && height > 0)) {
                  failPreview()
                  return
                }
                const firstExposure =
                  animateOnDecode.current && !props.revealed.has(props.asset.id)
                props.revealed.add(props.asset.id)
                setPreview({
                  source: props.source,
                  phase: firstExposure ? 'developing' : 'ready',
                  width,
                  height,
                })
                props.onDecoded?.(props.source, width, height, firstExposure)
              }}
              onError={failPreview}
            />
          </span>
        </ImageSurface>
      </div>
      {!props.onPreviewError && !decoded && !failed && (
        <span className='image-create-preview-loading' role='status'>
          <ImageIcon aria-hidden='true' />
          {t('Preparing preview')}
        </span>
      )}
      {!props.onPreviewError && failed && (
        <div className='image-create-empty-result' role='status'>
          <ImageIcon aria-hidden='true' />
          <strong>{t('Preview unavailable')}</strong>
          <Button
            className='image-create-button'
            variant='outline'
            onClick={props.onRetry}
          >
            <RotateCw aria-hidden='true' />
            {t('Retry')}
          </Button>
        </div>
      )}
      <div className='image-create-preview-tools'>
        {width > 0 && height > 0 && (
          <span className='image-create-stage-label'>
            <ImageIcon aria-hidden='true' />
            {width} × {height}
          </span>
        )}
        <div
          className='image-create-view-controls'
          role='group'
          aria-label={t('Image details')}
        >
          <button
            type='button'
            aria-pressed={view === 'fit'}
            disabled={!decoded}
            onClick={() => setView('fit')}
          >
            {t('Fit image')}
          </button>
          <button
            type='button'
            aria-label={t('Actual size')}
            title={t('Actual size')}
            aria-pressed={view === 'actual'}
            disabled={!decoded}
            onClick={() => {
              finish()
              setView('actual')
            }}
          >
            100%
          </button>
          {decoded && props.onOpen && (
            <button
              type='button'
              className='image-create-zoom'
              onClick={() => {
                finish()
                props.onOpen?.()
              }}
              aria-label={t('View image details')}
            >
              <Maximize2 aria-hidden='true' />
            </button>
          )}
        </div>
      </div>
    </>
  )
}

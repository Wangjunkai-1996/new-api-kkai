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
import { X } from 'lucide-react'
import { useCallback, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { DialogClose, DialogContent, DialogTitle } from '@/components/ui/dialog'

import {
  getImageCustomSizeError,
  parseImageDimensions,
  validateImageParameterValue,
} from '../image-parameters'
import {
  groupImageSizeOptions,
  imageSizeRatio,
  imageSizeTier,
} from '../image-size-options'
import type { ImageSelectParameter, ImageSizeConstraints } from '../types'
import { ImageCustomSizeInputs } from './image-custom-size-inputs'
import { ImageSizePreview, ImageSizeThumbnail } from './image-size-preview'

export function ImageSizeDialog(props: {
  parameter: ImageSelectParameter
  constraints?: ImageSizeConstraints
  value: string
  onApply: (value: string) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const { parameter, constraints } = props
  const observeViewport = useCallback((popup: HTMLDivElement | null) => {
    const viewport = window.visualViewport
    if (!popup || !viewport) return
    const fitKeyboard = () => {
      if (viewport.scale !== 1) {
        popup.style.removeProperty('--picker-viewport-height')
        popup.style.removeProperty('--picker-viewport-bottom')
        return
      }
      const bottom = Math.max(
        0,
        window.innerHeight - viewport.offsetTop - viewport.height
      )
      popup.style.setProperty(
        '--picker-viewport-height',
        `${viewport.height}px`
      )
      popup.style.setProperty('--picker-viewport-bottom', `${bottom}px`)
    }
    fitKeyboard()
    viewport.addEventListener('resize', fitKeyboard)
    viewport.addEventListener('scroll', fitKeyboard)
    return () => {
      viewport.removeEventListener('resize', fitKeyboard)
      viewport.removeEventListener('scroll', fitKeyboard)
    }
  }, [])

  const [draft, setDraft] = useState(() => ({
    custom: Boolean(
      constraints &&
      parseImageDimensions(props.value) &&
      !parameter.options.some((option) => option.value === props.value)
    ),
    value: props.value,
  }))
  const { groups, otherOptions } = groupImageSizeOptions(parameter.options)
  const customError =
    draft.custom && constraints
      ? getImageCustomSizeError(draft.value, constraints)
      : undefined
  const valid =
    !customError &&
    !validateImageParameterValue(parameter, draft.value, undefined, constraints)
  const size = valid ? parseImageDimensions(draft.value) : undefined
  const ratio = size && imageSizeRatio(size)
  const selected = parameter.options.find(
    (option) => option.value === draft.value
  )
  const selectedTier = selected && imageSizeTier(selected.label)
  const resolutions = ratio && !draft.custom ? groups.get(ratio) : undefined
  let summary = selected?.label ?? (draft.value || '—')
  if (size) summary = `${size.width} × ${size.height} px`
  else if (draft.custom) summary = '—'
  const unavailable = !valid && !draft.custom && Boolean(draft.value)
  const selectPreset = (value: string) => setDraft({ custom: false, value })

  return (
    <DialogContent
      ref={observeViewport}
      className='image-size-picker-dialog'
      showCloseButton={false}
    >
      <header className='image-size-picker-header'>
        <span className='image-size-picker-title-icon' aria-hidden='true' />
        <DialogTitle className='image-size-picker-title'>
          {t('Choose image size')}
        </DialogTitle>
        <DialogClose
          type='button'
          className='image-size-picker-close'
          aria-label={t('Close')}
        >
          <X size={18} aria-hidden='true' />
        </DialogClose>
      </header>
      <div className='image-size-picker-body'>
        <ImageSizePreview
          width={size?.width}
          height={size?.height}
          ratioLabel={ratio}
          caption={selected?.label}
        />
        <section className='image-size-picker-options'>
          <div className='image-size-picker-label' id={`${id}-ratios`}>
            {t('Aspect ratio')}
          </div>
          <div
            className='image-size-picker-ratios'
            role='group'
            aria-labelledby={`${id}-ratios`}
          >
            {[...groups].map(([label, options]) => {
              const [width, height] = label.split(':').map(Number)
              return (
                <button
                  key={label}
                  type='button'
                  className='image-size-picker-ratio'
                  aria-pressed={!draft.custom && ratio === label}
                  onClick={() => {
                    if (!draft.custom && ratio === label) return
                    const next =
                      options.find(
                        (option) =>
                          selectedTier &&
                          imageSizeTier(option.label) === selectedTier
                      ) ?? options[0]
                    selectPreset(next.value)
                  }}
                >
                  <ImageSizeThumbnail width={width} height={height} />
                  <b>{label}</b>
                </button>
              )
            })}
            {otherOptions.map((option) => (
              <button
                key={`other-${option.value}`}
                type='button'
                className='image-size-picker-ratio'
                aria-pressed={!draft.custom && draft.value === option.value}
                onClick={() => selectPreset(option.value)}
              >
                <b>{option.label}</b>
              </button>
            ))}
            {constraints && (
              <button
                type='button'
                className='image-size-picker-ratio'
                aria-label={t('Custom pixel size')}
                aria-pressed={draft.custom}
                onClick={() => {
                  if (draft.custom) return
                  setDraft({
                    custom: true,
                    value: parseImageDimensions(draft.value)
                      ? draft.value
                      : 'x',
                  })
                }}
              >
                <span
                  className='image-size-picker-thumbnail'
                  aria-hidden='true'
                >
                  <span className='image-size-picker-custom-shape' />
                </span>
                <b>{t('Custom')}</b>
              </button>
            )}
          </div>
          {draft.custom && constraints && (
            <>
              <div className='image-size-picker-label image-size-picker-lower'>
                {t('Custom pixels')}
              </div>
              <ImageCustomSizeInputs
                value={draft.value}
                constraints={constraints}
                error={customError}
                onChange={(value) => setDraft({ custom: true, value })}
              />
            </>
          )}
          {resolutions && (
            <>
              <div
                id={`${id}-sizes`}
                className='image-size-picker-label image-size-picker-lower'
              >
                {t('Output resolution')}
              </div>
              <div
                className='image-size-picker-resolutions'
                role='group'
                aria-labelledby={`${id}-sizes`}
              >
                {resolutions.map((option) => (
                  <button
                    type='button'
                    className='image-size-picker-resolution'
                    key={option.value}
                    aria-pressed={draft.value === option.value}
                    onClick={() => selectPreset(option.value)}
                  >
                    <b>{imageSizeTier(option.label) ?? option.label}</b>
                    <small>{option.value.replace('x', ' × ')}</small>
                  </button>
                ))}
              </div>
            </>
          )}
          {unavailable && (
            <p className='image-size-picker-error' role='status'>
              {t('This size is unavailable for the current model.')}
            </p>
          )}
          {!parameter.required && (
            <button
              type='button'
              className='image-size-picker-clear'
              onClick={() => selectPreset('')}
            >
              {t('Clear selection')}
            </button>
          )}
        </section>
      </div>
      <footer className='image-size-picker-footer'>
        <div className='image-size-picker-summary'>
          <span>{t('Output size')}</span>
          <strong aria-live='polite'>{summary}</strong>
        </div>
        <div className='image-size-picker-actions'>
          <DialogClose type='button' className='image-size-picker-cancel'>
            {t('Cancel')}
          </DialogClose>
          <button
            type='button'
            className='image-size-picker-apply'
            disabled={!valid}
            onClick={() => {
              if (valid) props.onApply(draft.value)
            }}
          >
            {t('Apply size')}
          </button>
        </div>
      </footer>
    </DialogContent>
  )
}

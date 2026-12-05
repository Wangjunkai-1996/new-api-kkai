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
import { ArrowLeftRight } from 'lucide-react'
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import type { getImageCustomSizeError } from '../image-parameters'
import type { ImageSizeConstraints } from '../types'

export function ImageCustomSizeInputs(props: {
  value: string
  constraints: ImageSizeConstraints
  error: ReturnType<typeof getImageCustomSizeError>
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const {
    step,
    max_edge: maxEdge,
    min_pixels: minPixels,
    max_pixels: maxPixels,
    max_aspect_ratio: maxRatio,
  } = props.constraints
  const [width = '', height = ''] = props.value.split('x')
  let message: string | undefined
  switch (props.error) {
    case 'dimensions':
      message = t('Enter a positive whole number for each dimension.')
      break
    case 'edge':
      message = t('Each edge must be {{maxEdge}} px or less.', { maxEdge })
      break
    case 'step':
      message = t('Width and height must be multiples of {{step}} px.', {
        step,
      })
      break
    case 'aspect':
      message = t(
        'The long edge can be at most {{maxRatio}} times the short edge.',
        { maxRatio }
      )
      break
    case 'pixels':
      message = t(
        'Total pixels must be between {{minPixels}} and {{maxPixels}}.',
        { minPixels, maxPixels }
      )
      break
  }
  const inputProps = {
    type: 'number',
    inputMode: 'numeric' as const,
    min: step,
    max: maxEdge,
    step,
    'aria-invalid': Boolean(message),
    'aria-describedby': message ? `${id}-limits ${id}-error` : `${id}-limits`,
  }
  return (
    <div className='image-size-picker-fields'>
      <div className='image-size-picker-inputs'>
        <label>
          {t('Width')}
          <input
            {...inputProps}
            aria-label={t('Custom width')}
            value={width}
            onChange={(event) =>
              props.onChange(`${event.target.value}x${height}`)
            }
          />
          <span>px</span>
        </label>
        <button
          type='button'
          className='image-size-picker-swap'
          aria-label={t('Swap width and height')}
          disabled={
            ![width, height].every(
              (edge) => Number.isSafeInteger(Number(edge)) && Number(edge) > 0
            )
          }
          onClick={() => props.onChange(`${height}x${width}`)}
        >
          <ArrowLeftRight size={17} aria-hidden='true' />
        </button>
        <label>
          {t('Height')}
          <input
            {...inputProps}
            aria-label={t('Custom height')}
            value={height}
            onChange={(event) =>
              props.onChange(`${width}x${event.target.value}`)
            }
          />
          <span>px</span>
        </label>
      </div>
      <p className='image-size-picker-help' id={`${id}-limits`}>
        {t(
          'Size limits: multiples of {{step}} px; each edge up to {{maxEdge}} px; {{minPixels}}–{{maxPixels}} total pixels; aspect ratio up to {{maxRatio}}:1.',
          { step, maxEdge, minPixels, maxPixels, maxRatio }
        )}
      </p>
      {message && (
        <p className='image-size-picker-error' role='status' id={`${id}-error`}>
          {message}
        </p>
      )}
    </div>
  )
}

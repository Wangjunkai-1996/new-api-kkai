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
import type { CSSProperties } from 'react'
import { useTranslation } from 'react-i18next'

import './image-size-picker.css'

function cropStyle(width: number, height: number): CSSProperties {
  const ratio = width / height
  // Anchor narrow crops on the girl's face and leave room for the dog in wide crops.
  const horizontalAnchor = Math.min(
    0.6,
    Math.max(0.28, 0.14 + (ratio - 1) * 1.4)
  )
  return {
    '--crop-ratio': ratio,
    backgroundPosition: `${horizontalAnchor * 100}% 13%`,
  } as CSSProperties
}

export function ImageSizeThumbnail(props: { width: number; height: number }) {
  return (
    <span className='image-size-picker-thumbnail' aria-hidden='true'>
      <span
        className='image-size-picker-art image-size-picker-swatch'
        style={cropStyle(props.width, props.height)}
      />
    </span>
  )
}

export function ImageSizePreview(props: {
  width?: number
  height?: number
  ratioLabel?: string
  caption?: string
}) {
  const { t } = useTranslation()
  const { width, height, ratioLabel } = props
  let orientation = props.caption
  let photo
  if (width && height) {
    if (width === height) {
      orientation = t('Square format')
    } else if (ratioLabel === '16:9') {
      orientation = t('Widescreen format')
    } else if (ratioLabel === '9:16') {
      orientation = t('Tall portrait format')
    } else {
      orientation =
        width > height ? t('Landscape format') : t('Portrait format')
    }
    photo = (
      <div
        className='image-size-picker-art image-size-picker-frame'
        style={cropStyle(width, height)}
        aria-hidden='true'
      >
        <span className='image-size-picker-ruler-x'>{width} px</span>
        <span className='image-size-picker-ruler-y'>{height} px</span>
      </div>
    )
  }
  return (
    <section
      className='image-size-picker-preview'
      aria-label={t('Reference image preview')}
    >
      <div className='image-size-picker-label'>
        {t('Reference image preview')}
      </div>
      <figure className='image-size-picker-proof'>
        <div className='image-size-picker-mat'>{photo}</div>
        <figcaption className='image-size-picker-caption'>
          <strong>{ratioLabel || '—'}</strong>
          {orientation && <span>{orientation}</span>}
        </figcaption>
      </figure>
    </section>
  )
}

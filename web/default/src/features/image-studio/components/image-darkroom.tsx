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
import { useEffect, useRef } from 'react'

import {
  mountImageLightField,
  type ImageLightFieldState,
} from './image-light-field'

import './image-darkroom.css'

export function ImageLightField(props: {
  state: ImageLightFieldState
  reduced: boolean
}) {
  const canvasRef = useRef<HTMLCanvasElement>(null)
  const fieldRef = useRef<ReturnType<typeof mountImageLightField> | null>(null)

  useEffect(() => {
    const canvas = canvasRef.current
    if (
      !canvas ||
      typeof CanvasRenderingContext2D === 'undefined' ||
      typeof ResizeObserver === 'undefined' ||
      typeof IntersectionObserver === 'undefined'
    ) {
      return
    }
    const context = canvas.getContext('2d')
    if (!context) return
    const field = mountImageLightField(canvas, context)
    fieldRef.current = field
    return () => {
      field.destroy()
      fieldRef.current = null
    }
  }, [])

  useEffect(() => {
    fieldRef.current?.update(props.state, props.reduced)
  }, [props.state, props.reduced])

  return (
    <canvas
      aria-hidden='true'
      className='image-darkroom-field'
      ref={canvasRef}
    />
  )
}

export function ImageExposureLayers(props: {
  source: string
  filterId: string
}) {
  return (
    <>
      <svg
        className='image-darkroom-filter'
        aria-hidden='true'
        focusable='false'
        width='0'
        height='0'
      >
        <defs>
          <filter id={props.filterId} colorInterpolationFilters='sRGB'>
            <feColorMatrix
              type='matrix'
              values='0 0 0 0 .90   0 0 0 0 .85   0 0 0 0 .79   .50 1.68 .17 0 -1.32'
            />
          </filter>
        </defs>
      </svg>
      <img
        className='image-darkroom-latent'
        src={props.source}
        alt=''
        aria-hidden='true'
        draggable={false}
        style={{ filter: `url("#${props.filterId}") blur(.8px)` }}
      />
      <img
        className='image-darkroom-silver'
        src={props.source}
        alt=''
        aria-hidden='true'
        draggable={false}
      />
    </>
  )
}

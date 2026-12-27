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

import { nanoid } from 'nanoid'
import { useRef, useState, type PointerEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

export type MaskRect = {
  id: string
  x: number
  y: number
  width: number
  height: number
}
type Point = Pick<MaskRect, 'x' | 'y'>

const bound = (value: number) => Math.min(1, Math.max(0, value))

function imagePoint(event: PointerEvent<HTMLDivElement>): Point {
  const box = event.currentTarget.getBoundingClientRect()
  return {
    x: bound((event.clientX - box.left) / box.width),
    y: bound((event.clientY - box.top) / box.height),
  }
}

function maskBetween(a: Point, b: Point): MaskRect | undefined {
  const x = Math.min(a.x, b.x)
  const y = Math.min(a.y, b.y)
  const width = Math.abs(b.x - a.x)
  const height = Math.abs(b.y - a.y)
  if (
    ![x, y, width, height].every(Number.isFinite) ||
    x < 0 ||
    y < 0 ||
    width <= 0 ||
    height <= 0 ||
    x + width > 1 ||
    y + height > 1
  ) {
    return
  }
  return { id: nanoid(), x, y, width, height }
}

export function RedactionEditor(props: {
  url: string
  rects: MaskRect[]
  disabled: boolean
  onChange: (next: MaskRect[]) => void
}) {
  const { t } = useTranslation()
  const origin = useRef<Point | null>(null)
  const [draft, setDraft] = useState<MaskRect>()
  const [scale, setScale] = useState(1)
  const [undo, setUndo] = useState<MaskRect[][]>([])
  const [ready, setReady] = useState(false)
  const [failed, setFailed] = useState(false)
  const fields: Record<Exclude<keyof MaskRect, 'id'>, string> = {
    x: t('Left (%)'),
    y: t('Top (%)'),
    width: t('Width (%)'),
    height: t('Height (%)'),
  }
  const update = (next: MaskRect[]) => {
    if (props.disabled) return
    setUndo([...undo.slice(-29), props.rects])
    props.onChange(next)
  }
  return (
    <div className='grid min-w-0 gap-3'>
      <p>
        {t(
          'Cover account numbers, names, photos, balances and unrelated details. Keep the payment result, amount, time and transaction ID visible.'
        )}
      </p>
      <div className='flex flex-wrap gap-2'>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={scale >= 3}
          onClick={() => setScale(scale + 0.5)}
        >
          {t('Zoom in')}
        </Button>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={scale <= 1}
          onClick={() => setScale(scale - 0.5)}
        >
          {t('Zoom out')}
        </Button>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={props.disabled || !ready || props.rects.length >= 20}
          onClick={() =>
            update([
              ...props.rects,
              { id: nanoid(), x: 0.1, y: 0.1, width: 0.4, height: 0.1 },
            ])
          }
        >
          {t('Add mask')}
        </Button>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={props.disabled || !undo.length}
          onClick={() => {
            props.onChange(undo.at(-1) ?? [])
            setUndo(undo.slice(0, -1))
          }}
        >
          {t('Undo')}
        </Button>
      </div>
      <div className='max-h-[42dvh] min-w-0 overflow-auto rounded-md border'>
        <div
          role='group'
          aria-label={t('Draw privacy masks')}
          className='relative cursor-crosshair touch-none select-none'
          style={{ width: `${scale * 100}%` }}
          onPointerDown={(event) => {
            if (
              !ready ||
              props.disabled ||
              !event.isPrimary ||
              event.button !== 0 ||
              props.rects.length >= 20
            ) {
              return
            }
            event.currentTarget.setPointerCapture(event.pointerId)
            origin.current = imagePoint(event)
          }}
          onPointerMove={(event) => {
            if (origin.current && event.isPrimary) {
              setDraft(maskBetween(origin.current, imagePoint(event)))
            }
          }}
          onPointerCancel={() => {
            origin.current = null
            setDraft(undefined)
          }}
          onPointerUp={(event) => {
            if (!origin.current || !event.isPrimary) return
            const next = maskBetween(origin.current, imagePoint(event))
            if (next) update([...props.rects, next])
            origin.current = null
            setDraft(undefined)
          }}
        >
          <img
            draggable={false}
            src={props.url}
            alt={t('Original payment screenshot')}
            onLoad={() => setReady(true)}
            onError={() => setFailed(true)}
            className='pointer-events-none block w-full'
          />
          {[...props.rects, draft].map(
            (rect, i) =>
              rect && (
                <span
                  key={rect.id}
                  aria-hidden='true'
                  className='pointer-events-none absolute overflow-hidden bg-black text-center text-xs text-white'
                  style={{
                    left: `${rect.x * 100}%`,
                    top: `${rect.y * 100}%`,
                    width: `${rect.width * 100}%`,
                    height: `${rect.height * 100}%`,
                  }}
                >
                  {i + 1}
                </span>
              )
          )}
        </div>
      </div>
      {failed && (
        <p role='alert'>{t('The image is temporarily unavailable.')}</p>
      )}
      {props.rects.map((rect, i) => (
        <fieldset
          key={rect.id}
          className='grid min-w-0 grid-cols-2 gap-2 sm:grid-cols-5'
          disabled={props.disabled}
        >
          <legend>{t('Mask {{number}}', { number: i + 1 })}</legend>
          {(Object.keys(fields) as (keyof typeof fields)[]).map((field) => (
            <label key={field} className='grid gap-1 text-xs'>
              {fields[field]}
              <input
                type='number'
                className='bg-background min-w-0 rounded-md border p-1.5 tabular-nums'
                min={field === 'x' || field === 'y' ? 0 : 0.1}
                max={100}
                step={0.1}
                value={Number((rect[field] * 100).toFixed(1))}
                onChange={(event) => {
                  const amount = event.currentTarget.valueAsNumber / 100
                  if (!Number.isFinite(amount)) return
                  const next = { ...rect, [field]: bound(amount) }
                  if (field === 'x') next.x = Math.min(next.x, 1 - rect.width)
                  if (field === 'y') next.y = Math.min(next.y, 1 - rect.height)
                  if (field === 'width') {
                    next.width = Math.min(1 - rect.x, Math.max(0.001, amount))
                  }
                  if (field === 'height') {
                    next.height = Math.min(1 - rect.y, Math.max(0.001, amount))
                  }
                  update(props.rects.map((r, j) => (i === j ? next : r)))
                }}
              />
            </label>
          ))}
          <Button
            variant='outline'
            type='button'
            size='sm'
            className='self-end'
            onClick={() =>
              update(props.rects.filter((_, index) => index !== i))
            }
          >
            {t('Remove')}
          </Button>
        </fieldset>
      ))}
    </div>
  )
}

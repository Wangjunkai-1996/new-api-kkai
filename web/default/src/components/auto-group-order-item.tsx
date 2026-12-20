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
import {
  ArrowDown01Icon,
  ArrowUp01Icon,
  Cancel01Icon,
  Drag01Icon,
} from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { ArrowDown, ArrowUp, GripVertical, X } from 'lucide-react'
import { Reorder, useDragControls } from 'motion/react'
import type { KeyboardEvent, PointerEvent, ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

type AutoGroupOrderItemProps = {
  group: string
  displayName?: string
  /** The reorder value when it differs from the shown name; defaults to `group`. */
  value?: string
  index: number
  count: number
  leading?: ReactNode
  children?: ReactNode
  content?: ReactNode
  details?: ReactNode
  onMove: (index: number, direction: 'up' | 'down') => void
  onRemove: (group: string) => void
}

export function AutoGroupOrderItem(props: AutoGroupOrderItemProps) {
  const { t } = useTranslation()
  const dragControls = useDragControls()
  const displayName = props.displayName || props.group

  const handleDragStart = (event: PointerEvent<HTMLButtonElement>) => {
    dragControls.start(event)
  }

  const handleDragKeyDown = (event: KeyboardEvent<HTMLButtonElement>) => {
    if (event.key === 'ArrowUp') {
      event.preventDefault()
      props.onMove(props.index, 'up')
    }
    if (event.key === 'ArrowDown') {
      event.preventDefault()
      props.onMove(props.index, 'down')
    }
  }

  return (
    <Reorder.Item
      value={props.value ?? props.group}
      dragListener={false}
      dragMomentum={false}
      dragControls={dragControls}
      className={
        props.content
          ? 'bg-muted/40 relative grid min-h-[58px] min-w-0 grid-cols-[24px_minmax(0,1fr)_auto] items-center gap-x-2 px-2 py-1.5 min-[541px]:grid-cols-[24px_16px_minmax(0,1fr)_auto_104px]'
          : 'bg-background relative flex min-w-0 items-center gap-2 rounded-lg border p-2'
      }
    >
      <Button
        type='button'
        variant='ghost'
        size='icon-sm'
        className='text-muted-foreground row-span-2 cursor-grab touch-none font-mono active:cursor-grabbing min-[541px]:row-span-1'
        aria-label={t('Drag {{group}} to reorder', { group: displayName })}
        title={t('Drag {{group}} to reorder', { group: displayName })}
        onPointerDown={handleDragStart}
        onKeyDown={handleDragKeyDown}
      >
        {props.content ? (
          <GripVertical aria-hidden className='size-4' />
        ) : (
          <HugeiconsIcon icon={Drag01Icon} strokeWidth={2} aria-hidden='true' />
        )}
      </Button>
      {props.leading}
      {props.content ?? (
        <div className='flex min-w-0 flex-1 flex-wrap items-center gap-2'>
          <span
            className='min-w-0 truncate text-sm font-medium'
            title={props.group}
          >
            {displayName}
          </span>
          {props.children}
        </div>
      )}
      <div className='flex shrink-0 gap-1'>
        <Button
          type='button'
          variant='ghost'
          size='icon-sm'
          disabled={props.index === 0}
          aria-label={t('Move {{group}} up', { group: displayName })}
          onClick={() => props.onMove(props.index, 'up')}
        >
          {props.content ? (
            <ArrowUp aria-hidden className='size-4' />
          ) : (
            <HugeiconsIcon
              icon={ArrowUp01Icon}
              strokeWidth={2}
              aria-hidden='true'
            />
          )}
        </Button>
        <Button
          type='button'
          variant='ghost'
          size='icon-sm'
          disabled={props.index === props.count - 1}
          aria-label={t('Move {{group}} down', { group: displayName })}
          onClick={() => props.onMove(props.index, 'down')}
        >
          {props.content ? (
            <ArrowDown aria-hidden className='size-4' />
          ) : (
            <HugeiconsIcon
              icon={ArrowDown01Icon}
              strokeWidth={2}
              aria-hidden='true'
            />
          )}
        </Button>
        <Button
          type='button'
          variant='ghost'
          size='icon-sm'
          aria-label={t('Remove {{group}}', { group: displayName })}
          onClick={() => props.onRemove(props.value ?? props.group)}
        >
          {props.content ? (
            <X aria-hidden className='size-4' />
          ) : (
            <HugeiconsIcon
              icon={Cancel01Icon}
              strokeWidth={2}
              aria-hidden='true'
            />
          )}
        </Button>
      </div>
      {props.details}
    </Reorder.Item>
  )
}

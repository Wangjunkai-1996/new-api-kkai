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
import { Dialog } from '@base-ui/react/dialog'
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from 'react'
import { useTranslation } from 'react-i18next'

import { CUSTOM_GROUP } from '../constants'
import { resolveApiKeyGroupFamily } from '../lib/api-key-group-family'
import type {
  ApiKeyGroupComboboxProps,
  ApiKeyGroupOption,
} from './api-key-group-combobox'
import {
  ApiKeyGroupFamilyMenu,
  type GroupOrderDraft,
} from './api-key-group-family-menu'
import { ApiKeyGroupSignal } from './api-key-group-signal'
import { ApiKeyGroupTrigger } from './api-key-group-trigger'

type MembersProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  options: ApiKeyGroupOption[]
  selected: string[]
  keyName?: string
  statusContent?: ReactNode
  maxCount: number
  onConfirm: (groups: string[], retry?: boolean) => void
  draft?: Omit<GroupOrderDraft, 'onSingle'>
  singleOptions?: ApiKeyGroupOption[]
  onSingle?: (id: string) => void
  returnFocus?: RefObject<HTMLElement | null>
}

export function ApiKeyGroupMembersPicker(props: MembersProps) {
  const [single, setSingle] = useState(false)
  if (single && props.singleOptions && props.open) {
    return (
      <GroupDialog
        open
        onOpenChange={(next) => {
          setSingle(false)
          props.onOpenChange(next)
        }}
        returnFocus={props.returnFocus}
      >
        <ApiKeyGroupFamilyMenu
          keyName={props.keyName}
          options={props.singleOptions}
          onSelect={(id) => {
            setSingle(false)
            props.onSingle?.(id)
          }}
          onEdit={() => setSingle(false)}
        />
      </GroupDialog>
    )
  }
  return (
    <GroupDialog
      open={props.open}
      multiple
      onOpenChange={(next) => {
        if (!props.draft?.saving) props.onOpenChange(next)
      }}
      returnFocus={props.returnFocus}
    >
      <ApiKeyGroupFamilyMenu
        keyName={props.keyName}
        options={props.options.filter(
          (option) =>
            !option.isAuto &&
            option.value !== 'auto' &&
            option.value !== CUSTOM_GROUP
        )}
        statusContent={props.statusContent}
        members={{
          selected: props.selected,
          maxCount: props.maxCount,
          draft: props.draft && {
            ...props.draft,
            onSingle: () => setSingle(true),
          },
          onConfirm: (ids, retry) => {
            if (props.draft) props.onConfirm(ids, retry)
            else props.onConfirm(ids)
            if (!props.draft?.immediate) props.onOpenChange(false)
          },
        }}
      />
    </GroupDialog>
  )
}

export function ApiKeyGroupFamilyPicker({
  ref,
  ...props
}: ApiKeyGroupComboboxProps) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [confirmed, setConfirmed] = useState<string>()
  const trigger = useRef<HTMLButtonElement>(null)
  const isCustom = props.custom && props.value === CUSTOM_GROUP
  const option = isCustom
    ? undefined
    : props.options.find((item) => item.value === props.value)
  const family = option && resolveApiKeyGroupFamily(option)
  const labels = {
    auto: t('Automatic routing'),
    mixed: t('Multiple providers'),
    other: t('Other groups'),
  }
  const familyLabel =
    family?.kind === 'provider' ? family.name : family && labels[family.kind]

  useEffect(() => {
    if (!confirmed || confirmed !== props.value) return
    const timer = window.setTimeout(() => setConfirmed(undefined), 850)
    return () => window.clearTimeout(timer)
  }, [confirmed, props.value])

  function changeOpen(next: boolean) {
    setOpen(next)
    if (next) {
      setConfirmed(undefined)
      props.onOpen?.()
    }
  }

  return (
    <GroupDialog
      open={open}
      onOpenChange={changeOpen}
      trigger={
        <Dialog.Trigger
          id={props.id}
          ref={trigger}
          disabled={props.disabled || props.pending}
          render={
            <ApiKeyGroupTrigger
              ref={ref}
              role='combobox'
              aria-label={props.triggerAriaLabel}
              aria-expanded={open}
              aria-invalid={props['aria-invalid']}
              aria-describedby={props['aria-describedby']}
              data-slot={props['data-slot'] ?? 'button'}
              data-form-root={props['data-form-root']}
              data-auto-group-effect={
                family?.kind === 'auto' ? 'trigger' : undefined
              }
              option={option}
              family={family}
              familyLabel={familyLabel}
              placeholder={props.placeholder}
              pending={props.pending}
              compact={props.compact}
              confirmed={Boolean(confirmed && confirmed === props.value)}
              crossGroupRetry={props.crossGroupRetry}
              customCount={isCustom ? props.custom?.groups.length : undefined}
              health={
                option &&
                !option.disabled && (
                  <ApiKeyGroupSignal group={option.value} variant='trigger' />
                )
              }
            />
          }
          onKeyDown={(event) => {
            if (!open && ['ArrowDown', 'ArrowUp'].includes(event.key)) {
              event.preventDefault()
              event.currentTarget.click()
            }
          }}
        />
      }
    >
      <ApiKeyGroupFamilyMenu
        options={props.options}
        selected={props.value}
        keyName={props.keyName}
        statusContent={props.statusContent}
        onEdit={
          props.custom &&
          (() => {
            setOpen(false)
            props.custom?.onEdit()
          })
        }
        customCount={isCustom ? props.custom?.groups.length : undefined}
        onSelect={(id) => {
          setOpen(false)
          if (id === props.value) return
          setConfirmed(id)
          props.onValueChange(id)
        }}
      />
    </GroupDialog>
  )
}

function GroupDialog(
  props: Pick<MembersProps, 'open' | 'onOpenChange' | 'returnFocus'> & {
    multiple?: boolean
    trigger?: ReactNode
    children: ReactNode
  }
) {
  const composing = useRef(false)
  const panelRef = useRef<HTMLDivElement | null>(null)
  const { multiple } = props
  const observe = useCallback(
    (panel: HTMLDivElement | null) => {
      panelRef.current = panel
      if (!panel) return
      const viewport = window.visualViewport
      const resize = () => {
        const height = viewport?.height ?? window.innerHeight
        const floating = window.innerWidth >= 660 && height > 500
        const size = floating
          ? Math.min(multiple ? 720 : 560, Math.round(height * 0.9))
          : height
        panel.toggleAttribute('data-floating', floating)
        panel.toggleAttribute('data-short', height < 430)
        panel.style.height = `${size}px`
        panel.style.top = `${(viewport?.offsetTop ?? 0) + (height - size) / 2}px`
      }
      resize()
      window.addEventListener('resize', resize)
      viewport?.addEventListener('resize', resize)
      viewport?.addEventListener('scroll', resize)
      return () => {
        window.removeEventListener('resize', resize)
        viewport?.removeEventListener('resize', resize)
        viewport?.removeEventListener('scroll', resize)
      }
    },
    [multiple]
  )

  return (
    <Dialog.Root
      open={props.open}
      onOpenChange={(next, details) => {
        if (
          details.reason === 'escape-key' &&
          (composing.current ||
            details.event.isComposing ||
            details.event.keyCode === 229)
        ) {
          details.cancel()
          return
        }
        composing.current = false
        props.onOpenChange(next)
      }}
    >
      {props.trigger}
      <Dialog.Portal>
        <Dialog.Backdrop className='fixed inset-0 z-50 bg-black/50 backdrop-blur-sm' />
        <Dialog.Popup
          ref={observe}
          className='kgrp-popover kgrp-panel'
          finalFocus={props.returnFocus}
          initialFocus={(type) => {
            if (
              type === 'touch' ||
              window.matchMedia('(pointer: coarse)').matches
            ) {
              return true
            }
            return panelRef.current?.querySelector('input')
          }}
          onCompositionStart={() => {
            composing.current = true
          }}
          onCompositionEnd={() => {
            composing.current = false
          }}
          onKeyDownCapture={(event) => {
            if (
              composing.current ||
              event.nativeEvent.isComposing ||
              event.keyCode === 229
            ) {
              event.stopPropagation()
              return
            }
            if (
              event.key === '/' &&
              !(event.target instanceof HTMLInputElement)
            ) {
              event.preventDefault()
              panelRef.current?.querySelector('input')?.focus()
            }
          }}
        >
          {props.children}
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  )
}

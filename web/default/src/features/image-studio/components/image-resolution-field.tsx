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
import { ChevronDown } from 'lucide-react'
import { useId, useState } from 'react'
import { useController, type Control } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Dialog, DialogTrigger } from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'

import {
  getImageSizeParameter,
  parseImageDimensions,
  validateImageParameterValue,
} from '../image-parameters'
import { imageSizeRatio, imageSizeTier } from '../image-size-options'
import type {
  ImageComposerValues,
  ImageModelProfile,
  ImageSelectParameter,
} from '../types'
import { ImageSizeDialog } from './image-size-dialog'

type ResolutionFieldProps = {
  control: Control<ImageComposerValues>
  profile: ImageModelProfile
  disabled?: boolean
  appliedSize?: string
}

export function ImageResolutionField(props: ResolutionFieldProps) {
  const parameter = getImageSizeParameter(props.profile)
  if (!parameter) return null
  return (
    <ResolutionControl
      key={`${props.profile.id}:${props.profile.specification_version}:${parameter.key}`}
      {...props}
      parameter={parameter}
    />
  )
}

function ResolutionControl(
  props: ResolutionFieldProps & { parameter: ImageSelectParameter }
) {
  const { t } = useTranslation()
  const id = useId()
  const { field, fieldState } = useController({
    control: props.control,
    name: `parameters.${props.parameter.key}`,
  })
  const value = typeof field.value === 'string' ? field.value : ''
  const [openedValue, setOpenedValue] = useState<string | null>(null)
  // External form resets and pending submissions invalidate an uncommitted selection.
  const open = openedValue !== null && openedValue === value && !props.disabled
  if (openedValue !== null && !open) setOpenedValue(null)

  const constraints = props.profile.specification.custom_size
  const unsupported =
    !!value &&
    !!validateImageParameterValue(
      props.parameter,
      value,
      undefined,
      constraints
    )
  const error = fieldState.error?.message
    ? t(fieldState.error.message)
    : undefined
  const option = props.parameter.options.find((item) => item.value === value)
  const size = parseImageDimensions(value)
  let summary = option?.label ?? (value || t('imageStudio.parameter.select'))
  if (size) {
    const tier = option ? imageSizeTier(option.label) : undefined
    summary = [imageSizeRatio(size), tier, `${size.width} × ${size.height} px`]
      .filter(Boolean)
      .join(' · ')
  }

  return (
    <fieldset
      className='image-create-size relative min-w-0 space-y-2'
      disabled={props.disabled}
    >
      {props.appliedSize && (
        <span
          key={props.appliedSize}
          className='image-create-size-flash pointer-events-none absolute inset-0 rounded-xl'
          aria-hidden='true'
        />
      )}
      <Label id={`${id}-label`} htmlFor={id}>
        {t('Resolution preset')}
      </Label>
      <Dialog
        open={open}
        onOpenChange={(next) =>
          setOpenedValue(next && !props.disabled ? value : null)
        }
      >
        <DialogTrigger
          id={id}
          ref={(element) => field.ref(element)}
          type='button'
          name={field.name}
          className='image-size-picker-trigger'
          disabled={props.disabled}
          aria-labelledby={`${id}-label`}
          aria-describedby={
            error || unsupported ? `${id}-summary ${id}-error` : `${id}-summary`
          }
          aria-invalid={Boolean(error || unsupported)}
          onBlur={field.onBlur}
        >
          <span id={`${id}-summary`}>{summary}</span>
          <ChevronDown aria-hidden='true' size={16} />
        </DialogTrigger>
        {open && (
          <ImageSizeDialog
            value={value}
            parameter={props.parameter}
            constraints={constraints}
            onApply={(nextValue) => {
              field.onChange(nextValue)
              setOpenedValue(null)
            }}
          />
        )}
      </Dialog>
      {(error || unsupported) && (
        <p id={`${id}-error`} className='text-destructive text-sm' role='alert'>
          {error || t('This size is unavailable for the current model.')}
        </p>
      )}
    </fieldset>
  )
}

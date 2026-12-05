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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useForm, useWatch } from 'react-hook-form'
import { describe, expect, test } from 'vitest'

import { Form } from '@/components/ui/form'

import { parseImageParameters } from '../image-parameters'
import type { ImageComposerValues, ImageModelProfile } from '../types'
import { ImageParameterFields } from './image-parameter-fields'
import { ImageResolutionField } from './image-resolution-field'

const profile: ImageModelProfile = {
  id: 7,
  model: 'gpt-image-2',
  display_name: 'GPT Image',
  description: '',
  provider_label: 'OpenAI',
  specification_version: 2,
  specification: {
    version: 2,
    custom_size: {
      max_edge: 3840,
      step: 16,
      min_pixels: 655360,
      max_pixels: 8294400,
      max_aspect_ratio: 3,
    },
    parameters: [
      {
        key: 'dimensions',
        label: 'Output size',
        request_key: 'size',
        control: 'select',
        required: true,
        options: [
          { value: '1024x1024', label: 'Square' },
          { value: '1536x1024', label: 'Landscape' },
        ],
      },
      {
        key: 'detail',
        label: 'Quality',
        request_key: 'quality',
        control: 'select',
        options: [{ value: 'high', label: 'High' }],
      },
      {
        key: 'watermark',
        label: 'Watermark',
        request_key: 'watermark',
        control: 'boolean',
      },
      {
        key: 'compression',
        label: 'Compression',
        request_key: 'compression',
        control: 'integer',
        min: 0,
        max: 100,
      },
    ],
  },
  default_parameters: {
    dimensions: '1024x1024',
    detail: 'high',
    watermark: false,
    compression: 90,
  },
  effective_max_outputs: 4,
  enabled: true,
  sort_order: 0,
  created_at: 1,
  updated_at: 1,
}

function Harness(props: { model?: ImageModelProfile; size?: string }) {
  const model = props.model ?? profile
  const form = useForm<ImageComposerValues>({
    defaultValues: {
      model_profile_id: model.id,
      prompt: 'A composition',
      parameters: {
        ...model.default_parameters,
        dimensions: props.size ?? '1024x1024',
      },
    },
  })
  const values = useWatch({ control: form.control })
  return (
    <Form {...form}>
      <ImageResolutionField control={form.control} profile={model} />
      <ImageParameterFields
        control={form.control}
        profile={model}
        group='quality'
      />
      <ImageParameterFields
        control={form.control}
        profile={model}
        group='advanced'
      />
      <output aria-label='Parameters'>
        {JSON.stringify(values.parameters)}
      </output>
    </Form>
  )
}

describe('resolution and parameter groups', () => {
  test('validates a custom draft, swaps its sides, and writes only the applied dimensions', async () => {
    const user = userEvent.setup()
    render(<Harness />)
    const parameters = screen.getByLabelText('Parameters')
    await user.click(screen.getByLabelText('Resolution preset'))
    await user.click(screen.getByRole('button', { name: 'Custom pixel size' }))
    const width = screen.getByLabelText('Custom width')
    const height = screen.getByLabelText('Custom height')
    const apply = screen.getByRole('button', { name: 'Apply size' })
    fireEvent.change(width, { target: { value: '1601' } })
    expect(width).toHaveAttribute('aria-invalid', 'true')
    expect(apply).toBeDisabled()
    fireEvent.change(width, { target: { value: '1600' } })
    await user.click(
      screen.getByRole('button', { name: 'Swap width and height' })
    )
    expect(width).toHaveValue(1024)
    expect(height).toHaveValue(1600)
    expect(JSON.parse(parameters.textContent ?? '{}').dimensions).toBe(
      '1024x1024'
    )
    await user.click(apply)
    expect(JSON.parse(parameters.textContent ?? '{}')).toEqual({
      dimensions: '1024x1600',
      detail: 'high',
      watermark: false,
      compression: 90,
    })
    expect(screen.getAllByLabelText('Quality')).toHaveLength(1)
    expect(
      screen.getByRole('switch', { name: 'Watermark' })
    ).toBeInTheDocument()
    expect(screen.getByLabelText('Compression')).toBeInTheDocument()
  })

  test('discards a ratio change on Escape and restores the applied preset and focus', async () => {
    const user = userEvent.setup()
    render(<Harness />)
    const trigger = screen.getByLabelText('Resolution preset')
    await user.click(trigger)
    await user.click(screen.getByRole('button', { name: '3:2' }))
    expect(
      screen.getByRole('button', { name: /Landscape.*1536 × 1024/ })
    ).toHaveAttribute('aria-pressed', 'true')
    await user.keyboard('{Escape}')
    await waitFor(() => expect(trigger).toHaveFocus())
    expect(trigger).toHaveTextContent('1024 × 1024')
    await user.click(trigger)
    expect(screen.getByRole('button', { name: '1:1' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
  })

  test('allows repairing an unsupported stored value in a preset-only model', async () => {
    const user = userEvent.setup()
    const restricted = {
      ...profile,
      specification: { ...profile.specification, custom_size: undefined },
    }
    render(<Harness model={restricted} size='2048x1536' />)
    const trigger = screen.getByLabelText('Resolution preset')
    expect(trigger).toHaveTextContent('2048 × 1536')
    await user.click(trigger)
    const apply = screen.getByRole('button', { name: 'Apply size' })
    expect(apply).toBeDisabled()
    expect(
      screen.queryByRole('button', { name: 'Custom pixel size' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '3:2' }))
    await user.click(apply)
    expect(trigger).toHaveTextContent('1536 × 1024')
  })

  test('keeps duplicate tier labels distinct and supports named non-pixel presets and optional clearing', async () => {
    const user = userEvent.setup()
    const model = structuredClone(profile)
    const dimensions = model.specification.parameters[0]
    if (dimensions?.control !== 'select') {
      throw new Error('Missing size options')
    }
    dimensions.required = false
    dimensions.options = [
      { value: '1200x960', label: 'Studio' },
      { value: '1600x1280', label: 'Studio' },
      { value: 'auto', label: 'Use model framing' },
    ]
    render(<Harness model={model} size='1200x960' />)
    const trigger = screen.getByLabelText('Resolution preset')
    const parameters = screen.getByLabelText('Parameters')
    await user.click(trigger)
    expect(screen.getByRole('button', { name: '5:4' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    await user.click(
      screen.getByRole('button', { name: /Studio.*1600 × 1280/ })
    )
    await user.click(screen.getByRole('button', { name: 'Apply size' }))
    expect(JSON.parse(parameters.textContent ?? '{}').dimensions).toBe(
      '1600x1280'
    )
    await user.click(trigger)
    await user.click(screen.getByRole('button', { name: 'Use model framing' }))
    await user.click(screen.getByRole('button', { name: 'Apply size' }))
    expect(JSON.parse(parameters.textContent ?? '{}').dimensions).toBe('auto')
    await user.click(trigger)
    await user.click(screen.getByRole('button', { name: 'Clear selection' }))
    await user.click(screen.getByRole('button', { name: 'Apply size' }))
    expect(
      parseImageParameters(model, JSON.parse(parameters.textContent ?? '{}'))
    ).toEqual({
      success: true,
      parameters: { detail: 'high', watermark: false, compression: 90 },
    })
  })

  test('drops an open draft when the model specification is replaced', async () => {
    const user = userEvent.setup()
    const { rerender } = render(<Harness />)
    await user.click(screen.getByLabelText('Resolution preset'))
    await user.click(screen.getByRole('button', { name: '3:2' }))
    const replacement = structuredClone(profile)
    replacement.specification_version += 1
    replacement.specification.version += 1
    const dimensions = replacement.specification.parameters[0]
    if (dimensions?.control !== 'select') {
      throw new Error('Missing size options')
    }
    dimensions.options = [{ value: '1024x1024', label: 'Square' }]
    rerender(<Harness model={replacement} />)
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(screen.getByLabelText('Resolution preset')).toHaveTextContent(
      '1024 × 1024'
    )
    await user.click(screen.getByLabelText('Resolution preset'))
    expect(
      screen.queryByRole('button', { name: '3:2' })
    ).not.toBeInTheDocument()
  })

  test('shows no resolution control for models without a size parameter', () => {
    const noSize = {
      ...profile,
      specification: {
        ...profile.specification,
        parameters: profile.specification.parameters.filter(
          (item) => item.request_key !== 'size'
        ),
      },
    }
    render(<Harness model={noSize} />)
    expect(screen.queryByLabelText('Resolution preset')).not.toBeInTheDocument()
    expect(screen.getByLabelText('Quality')).toBeInTheDocument()
    expect(
      screen.getByRole('switch', { name: 'Watermark' })
    ).toBeInTheDocument()
  })
})

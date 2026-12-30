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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import type { ImageDirectReferenceRow } from '../hooks/use-image-direct-references'
import type { ImageReferencesController } from '../hooks/use-image-references'
import { ImageReferenceField } from './image-reference-field'

const file = new File(['reference'], 'forest.png', { type: 'image/png' })
const secondFile = new File(['another reference'], 'river.png', {
  type: 'image/png',
})
const createObjectURL = vi.fn(() => 'blob:reference-preview')
const revokeObjectURL = vi.fn()

const controller: ImageReferencesController = {
  rows: [
    { id: 11, file, pending: false },
    { id: 22, file: secondFile, pending: true },
  ],
  files: [file],
  fileIds: [11],
  metadata: [],
  processing: true,
  error: null,
  select: vi.fn(),
  replace: vi.fn(),
  replaceAt: vi.fn(),
  removeRow: vi.fn(),
  moveRow: vi.fn(),
  clear: vi.fn(),
}

beforeEach(() => {
  vi.stubGlobal(
    'URL',
    Object.assign(class extends URL {}, { createObjectURL, revokeObjectURL })
  )
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

describe('reference upload feedback', () => {
  test('previews pending rows and shows byte progress independently of validation', () => {
    const rows = new Map<number, ImageDirectReferenceRow>([
      [11, { phase: 'ready' }],
    ])
    const view = render(
      <ImageReferenceField
        controller={controller}
        maxReferenceImages={8}
        maxReferenceBytes={8 * 1024 * 1024}
        maxReferenceTotalBytes={24 * 1024 * 1024}
        uploadRows={rows}
        disabled={false}
      />
    )
    const pendingRow = screen.getAllByRole('listitem')[1]
    expect(within(pendingRow).getByRole('img')).toBeVisible()
    expect(within(pendingRow).getByText('Preparing')).toBeVisible()
    expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()

    rows.set(22, { phase: 'uploading', progress: 42 })
    view.rerender(
      <ImageReferenceField
        controller={controller}
        maxReferenceImages={8}
        uploadRows={rows}
        disabled={false}
      />
    )
    expect(screen.getByRole('progressbar', { name: 'river.png' })).toHaveValue(
      42
    )
    expect(screen.getByText('Reference ready')).toBeVisible()

    rows.set(22, { phase: 'validating', progress: 100 })
    view.rerender(
      <ImageReferenceField
        controller={controller}
        maxReferenceImages={8}
        uploadRows={rows}
        disabled={false}
      />
    )
    expect(
      within(pendingRow).getByText('Uploaded · checking image')
    ).toBeVisible()
    expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  })

  test('exposes separate recovery actions and targets only the affected reference', async () => {
    const user = userEvent.setup()
    const onRetryUpload = vi.fn()
    const rows = new Map<number, ImageDirectReferenceRow>([
      [11, { phase: 'failed', action: 'resume', error: 'upload_failed' }],
      [22, { phase: 'delayed', action: 'check', error: 'validation_pending' }],
    ])
    render(
      <ImageReferenceField
        controller={controller}
        maxReferenceImages={2}
        uploadRows={rows}
        onRetryUpload={onRetryUpload}
        disabled={false}
      />
    )
    await user.click(screen.getByRole('button', { name: 'Continue upload' }))
    await user.click(screen.getByRole('button', { name: 'Check again' }))
    expect(onRetryUpload.mock.calls).toEqual([[11], [22]])
    expect(screen.getByText('Reference image limit reached')).toBeVisible()
    expect(screen.getByLabelText('imageStudio.referenceImages')).toBeDisabled()
  })

  test('explains the format mismatch and keeps retryable server errors separate', async () => {
    const user = userEvent.setup()
    const onRetryUpload = vi.fn()
    const rows = new Map<number, ImageDirectReferenceRow>([
      [
        11,
        {
          phase: 'failed',
          action: 'replace',
          error: 'validation_failed',
          imageError: {
            reason: 'reference_mime_mismatch',
            params: { declared: 'png', detected: 'webp' },
          },
        },
      ],
      [22, { phase: 'failed', action: 'restart', error: 'image_read_failed' }],
    ])
    render(
      <ImageReferenceField
        controller={controller}
        maxReferenceImages={8}
        uploadRows={rows}
        onRetryUpload={onRetryUpload}
        disabled={false}
      />
    )
    const [first, second] = screen.getAllByRole('listitem')
    expect(within(first).getByRole('status')).toHaveTextContent(
      'forest.png · Marked as PNG, detected as WebP. Export as JPG or PNG.'
    )
    expect(
      within(first).getByRole('button', { name: 'Replace image' })
    ).toBeVisible()
    expect(within(second).getByRole('status')).toHaveTextContent(
      'The server could not read the uploaded file.'
    )
    await user.click(
      within(second).getByRole('button', { name: 'Restart upload' })
    )
    expect(onRetryUpload).toHaveBeenCalledExactlyOnceWith(22)
  })

  test('explains a full upload queue and offers a targeted retry', async () => {
    const user = userEvent.setup()
    const onRetryUpload = vi.fn()
    const rows = new Map<number, ImageDirectReferenceRow>([
      [11, { phase: 'failed', action: 'resume', error: 'capacity' }],
    ])
    render(
      <ImageReferenceField
        controller={controller}
        maxReferenceImages={8}
        uploadRows={rows}
        onRetryUpload={onRetryUpload}
        disabled={false}
      />
    )
    expect(
      screen.getByText('Reference upload limit reached. Try again later.')
    ).toBeVisible()
    expect(screen.queryByText('Upload interrupted')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Retry upload' }))
    expect(onRetryUpload).toHaveBeenCalledExactlyOnceWith(11)
  })
})

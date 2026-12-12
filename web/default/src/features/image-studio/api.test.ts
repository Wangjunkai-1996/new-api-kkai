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
import assert from 'node:assert/strict'

import { describe, test, expect, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  buildImageEditFormData,
  createAsyncImageGeneration,
  createImageGeneration,
  getImageGenerations,
  getImageGenerationInput,
  lookupImageSubmission,
  quoteAsyncImageGeneration,
} from './api'
import type { CreateImageEditRequest } from './types'

vi.mock('@/lib/api', () => ({ api: { get: vi.fn(), post: vi.fn() } }))

describe('image edit transport', () => {
  test('sends the legacy reference field for one image', () => {
    const request: CreateImageEditRequest = {
      token_id: 3,
      model: 'gpt-image-2',
      prompt: 'change the lighting',
      parameters: { size: '1024x1024', count: 1 },
      reference: { sha256: 'a'.repeat(64), size_bytes: 9 },
      quote_token: 'opaque.edit.quote',
    }
    const image = new File(['reference'], 'reference.png', {
      type: 'image/png',
    })

    const body = buildImageEditFormData(request, [image])

    assert.deepEqual(JSON.parse(body.get('request') as string), request)
    assert.equal(body.getAll('image').length, 1)
  })

  test('sends eight references as ordered repeated image fields', async () => {
    const images = Array.from({ length: 8 }, (_, index) => {
      const format = index === 1 ? 'webp' : 'png'
      return new File(
        [`reference-${index + 1}`],
        `reference-${index + 1}.${format}`,
        { type: `image/${format}` }
      )
    })
    const request: CreateImageEditRequest = {
      token_id: 3,
      model: 'gpt-image-2',
      prompt: 'change the lighting',
      parameters: { size: '1024x1024', count: 1 },
      references: images.map((image, index) => ({
        sha256: String(index + 1).repeat(64),
        size_bytes: image.size,
      })),
      quote_token: 'opaque.edit.quote',
    }

    const body = buildImageEditFormData(request, images)

    assert.deepEqual(
      [...body.keys()],
      ['request', ...images.map(() => 'image')]
    )
    assert.equal(body.getAll('request').length, 1)
    assert.equal(body.getAll('image').length, 8)
    const encodedRequest = body.get('request')
    assert.equal(typeof encodedRequest, 'string')
    assert.deepEqual(JSON.parse(encodedRequest as string), request)
    const encodedImages = body.getAll('image')
    for (const [index, encodedImage] of encodedImages.entries()) {
      assert.ok(encodedImage instanceof File)
      assert.equal(encodedImage.name, images[index].name)
      assert.equal(encodedImage.type, images[index].type)
      assert.deepEqual(
        new Uint8Array(await encodedImage.arrayBuffer()),
        new Uint8Array(await images[index].arrayBuffer())
      )
    }
  })
})

describe('generation input recovery', () => {
  test('preserves reference order without submitting another generation', async () => {
    const input = {
      generation_id: 5,
      mode: 'edit',
      references_available: true,
      references: [8, 3].map((id) => ({
        id,
        sha256: 'a'.repeat(64),
        size_bytes: 128,
        mime_type: 'image/png',
        width: 1024,
        height: 1536,
      })),
    }
    vi.mocked(api.get).mockResolvedValue({
      data: { success: true, data: input },
    })

    expect(await getImageGenerationInput(5)).toEqual(input)
    expect(api.get).toHaveBeenCalledWith(
      '/api/image-studio/generations/5/input',
      { disableDuplicate: true, skipErrorHandler: true }
    )
    expect(api.post).not.toHaveBeenCalled()
  })

  test.each([
    { generation_id: 6, mode: 'unknown', references_available: false },
    { generation_id: 5, mode: 'edit', references_available: true },
  ])('rejects mismatched or incomplete reusable inputs', async (input) => {
    vi.mocked(api.get).mockResolvedValue({
      data: { success: true, data: { ...input, references: [] } },
    })
    await expect(getImageGenerationInput(5)).rejects.toThrow()
    expect(api.post).not.toHaveBeenCalled()
  })
})

describe('durable image submissions', () => {
  test('reads a failed submission and preserves history when optional descriptions are old or malformed', async () => {
    const task = {
      id: 21,
      model_profile_id: 1,
      specification_version: 1,
      model: 'image',
      prompt: 'edit',
      parameters: {},
      request_id: 'req-21',
      status: 'failed',
      requested_count: 1,
      succeeded_count: 0,
      final_quota: 7,
      started_at: 1,
      finished_at: 2,
      created_at: 1,
      assets: [],
      error_code: 'image_reference_invalid',
      error_message: 'Private upstream text',
    }
    const description = {
      reason: 'reference_mime_mismatch',
      params: { reference_index: 2, declared: 'png', detected: 'jpeg' },
    }
    const valid = { ...task, image_error: description }
    vi.mocked(api.post).mockRejectedValueOnce({
      isAxiosError: true,
      response: {
        status: 400,
        data: {
          success: false,
          data: valid,
          image_error: { reason: 'unknown' },
        },
      },
    })
    const submitted = await createImageGeneration(
      {
        model: 'image',
        prompt: 'edit',
        token_id: 1,
        parameters: {},
        quote_token: 'quote',
      },
      'receipt'
    )
    expect(submitted).toEqual(valid)
    const invalid = [
      { reason: 'new_reason' },
      { ...description, version: 2 },
      {
        reason: 'reference_format_unsupported',
        params: { reference_index: 9 },
      },
      { reason: 'reference_format_unsupported', params: { detected: 'png' } },
      {
        reason: 'reference_mime_mismatch',
        params: { detected: 'raw/private' },
      },
      { reason: 'response_format_b64_only', params: { filename: 'private' } },
    ]
    const resultErrors = [
      'image_local_file_required',
      'image_text_only',
      'image_result_missing',
      'image_upstream_quota_exhausted',
      'upstream_outcome_unknown',
      'image_request_timeout',
    ].map((reason) => ({ ...task, image_error: { reason } }))
    vi.mocked(api.get).mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          items: [
            valid,
            task,
            ...invalid.map((image_error) => ({ ...task, image_error })),
            ...resultErrors,
          ],
          next_cursor: 'more',
        },
      },
    })
    const history = await getImageGenerations({})
    expect(history.next_cursor).toBe('more')
    expect(history.items[0]).toEqual(submitted)
    expect(history.items.slice(1)).toEqual([
      ...Array(invalid.length + 1).fill(task),
      ...resultErrors,
    ])
  })

  test('looks up a receipt without replaying files or creating a request', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: { success: true, data: { state: 'not_found' } },
    })
    expect(await lookupImageSubmission('receipt-key')).toEqual({
      state: 'not_found',
    })
    expect(api.get).toHaveBeenCalledWith(
      '/api/image-studio/submissions/lookup',
      {
        headers: { 'Idempotency-Key': 'receipt-key' },
        disableDuplicate: true,
        skipErrorHandler: true,
      }
    )
    expect(api.post).not.toHaveBeenCalled()
  })

  test('quotes ready assets and submits only their ordered IDs with the receipt key', async () => {
    const quote = {
      quota: 5,
      display_amount: '$0.05',
      quote_token: 'quote',
      expires_at: 1234,
    }
    const generation = {
      id: 1,
      model_profile_id: 1,
      specification_version: 1,
      model: 'gpt-image-2',
      prompt: 'edit',
      parameters: {},
      request_id: 'request',
      status: 'submitting',
      requested_count: 1,
      succeeded_count: 0,
      final_quota: 0,
      started_at: 0,
      finished_at: 0,
      created_at: 1,
      assets: [],
    }
    vi.mocked(api.post)
      .mockResolvedValueOnce({ data: { success: true, data: quote } })
      .mockResolvedValueOnce({ data: { success: true, data: generation } })
    const request = {
      token_id: 11,
      model: 'gpt-image-2',
      prompt: 'edit',
      parameters: {},
      mode: 'edit' as const,
      asset_ids: [8, 3],
    }
    expect(await quoteAsyncImageGeneration(request)).toEqual(quote)
    expect(
      await createAsyncImageGeneration(
        { ...request, quote_token: quote.quote_token },
        'receipt-key'
      )
    ).toEqual(generation)
    expect(api.post).toHaveBeenLastCalledWith(
      '/api/image-studio/generations',
      { ...request, quote_token: 'quote' },
      {
        headers: { 'Idempotency-Key': 'receipt-key' },
        skipErrorHandler: true,
      }
    )
  })

  test('rejects a found receipt without its generation instead of allowing resubmission', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: { success: true, data: { state: 'found' } },
    })
    await expect(lookupImageSubmission('receipt-key')).rejects.toThrow()
    expect(api.post).not.toHaveBeenCalled()
  })
})

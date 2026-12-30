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
import { act, renderHook, waitFor } from '@testing-library/react'
import { AxiosError } from 'axios'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { useImageDirectReferences } from './hooks/use-image-direct-references'
import { uploadImageReference } from './image-upload'
import {
  completeImageUpload,
  createImageUpload,
  getImageUpload,
  listImageUploadParts,
  signImageUploadPart,
  type ImageUploadReservation,
} from './image-upload-api'

vi.mock('./image-upload-api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./image-upload-api')>()),
  createImageUpload: vi.fn(),
  getImageUpload: vi.fn(),
  listImageUploadParts: vi.fn(),
  signImageUploadPart: vi.fn(),
  completeImageUpload: vi.fn(),
}))

const metadata = (id: number) => ({
  sha256: String(id).repeat(64),
  size_bytes: 100,
})

const reservation = (
  id: number,
  state: ImageUploadReservation['asset']['state'] = 'ready',
  failure_reason?: string
): ImageUploadReservation => ({
  asset: {
    id,
    state,
    mime_type: 'image/png',
    ...metadata(id),
    failure_reason,
  },
  upload_mode: 'multipart',
  part_size: 5 * 1024 * 1024,
  expires_at: Math.floor(Date.now() / 1000) + 3600,
  max_size_bytes: 32 * 1024 * 1024,
})

const image = (id: number) =>
  new File([String(id).repeat(100)], `reference-${id}.png`, {
    type: 'image/png',
  })

function upload(
  options: Partial<Parameters<typeof uploadImageReference>[0]> = {}
) {
  return uploadImageReference({
    userId: 11,
    file: image(1),
    metadata: metadata(1),
    signal: new AbortController().signal,
    onProgress: vi.fn(),
    ...options,
  })
}

function responseError(status: number, code: string) {
  const error = new AxiosError('mock image upload error')
  error.response = {
    status,
    data: { code },
  } as NonNullable<AxiosError['response']>
  return error
}

const puts: ControlledPart[] = []
class ControlledPart extends EventTarget {
  upload = new EventTarget()
  status = 200
  url = ''
  aborted = false
  exposeEtag = true

  open(method: string, url: string) {
    expect(method).toBe('PUT')
    this.url = url
  }
  send() {
    puts.push(this)
  }
  abort() {
    this.aborted = true
    this.dispatchEvent(new Event('abort'))
  }
  report(bytes: number) {
    this.upload.dispatchEvent(
      new ProgressEvent('progress', {
        lengthComputable: true,
        total: 100,
        loaded: bytes,
      })
    )
  }
  complete() {
    this.dispatchEvent(new Event('load'))
  }
  getAllResponseHeaders() {
    return this.exposeEtag ? 'etag: stored-etag' : 'content-type: image/png'
  }
}

beforeEach(() => {
  localStorage.clear()
  puts.length = 0
  vi.stubGlobal('XMLHttpRequest', ControlledPart)
  vi.resetAllMocks()
  vi.mocked(listImageUploadParts).mockResolvedValue([])
  vi.mocked(signImageUploadPart).mockImplementation(async (id, part) => ({
    method: 'PUT',
    url: `https://example.invalid/${id}/${part}`,
    headers: {},
    expires_at: Math.floor(Date.now() / 1000) + 900,
  }))
  vi.mocked(getImageUpload).mockImplementation(async (id) => reservation(id))
  vi.mocked(completeImageUpload).mockImplementation(
    async (id) => reservation(id, 'validating').asset
  )
})

afterEach(() => vi.unstubAllGlobals())

test('removing a row releases its PUT slot when storage omitted the ETag', async () => {
  vi.mocked(createImageUpload).mockImplementation(async (request) =>
    reservation(Number(request.sha256[0]), 'pending_upload')
  )
  const controller = new AbortController()
  const upload1 = upload({ signal: controller.signal }).catch((error) => error)
  const upload2 = upload({ file: image(2), metadata: metadata(2) })
  const upload3 = upload({ file: image(3), metadata: metadata(3) })
  await waitFor(() => expect(puts).toHaveLength(2))
  const logger = vi.spyOn(console, 'error').mockImplementation(() => undefined)
  puts[0].exposeEtag = false
  puts[0].complete()
  logger.mockRestore()
  controller.abort()
  await expect(upload1).resolves.toMatchObject({ name: 'AbortError' })
  await waitFor(() => expect(puts).toHaveLength(3))
  puts[1].complete()
  puts[2].complete()
  await expect(Promise.all([upload2, upload3])).resolves.toMatchObject([
    { id: 2, state: 'ready' },
    { id: 3, state: 'ready' },
  ])
})

test('reuses ready assets and polls validating assets without sending original bytes', async () => {
  vi.mocked(createImageUpload)
    .mockResolvedValueOnce(reservation(1, 'validating'))
    .mockResolvedValueOnce(reservation(2))
  const progress = vi.fn()
  await expect(upload({ onProgress: progress })).resolves.toMatchObject({
    id: 1,
    state: 'ready',
  })
  await expect(
    upload({ file: image(2), metadata: metadata(2) })
  ).resolves.toMatchObject({
    id: 2,
    state: 'ready',
  })
  expect(getImageUpload).toHaveBeenCalledExactlyOnceWith(
    1,
    expect.any(AbortSignal)
  )
  expect(progress).toHaveBeenCalledWith({ phase: 'validating', assetId: 1 })
  expect(puts).toHaveLength(0)
  expect(createImageUpload).toHaveBeenNthCalledWith(
    1,
    { ...metadata(1), mime_type: 'image/png' },
    expect.any(String),
    expect.any(AbortSignal)
  )
})

test('resumes with confirmed parts and checks the asset after a lost completion response', async () => {
  vi.mocked(createImageUpload).mockResolvedValue(
    reservation(1, 'pending_upload')
  )
  vi.mocked(listImageUploadParts).mockResolvedValue([
    { part_number: 1, size_bytes: 100, etag: 'stored-etag' },
  ])
  vi.mocked(completeImageUpload).mockRejectedValueOnce(
    new AxiosError('Network Error')
  )
  await expect(upload()).resolves.toMatchObject({ id: 1, state: 'ready' })
  expect(completeImageUpload).toHaveBeenCalledExactlyOnceWith(
    1,
    [{ part_number: 1, etag: 'stored-etag' }],
    expect.any(AbortSignal)
  )
  expect(getImageUpload).toHaveBeenCalledExactlyOnceWith(
    1,
    expect.any(AbortSignal)
  )
  expect(signImageUploadPart).not.toHaveBeenCalled()
  expect(puts).toHaveLength(0)
})

test('keeps the same upload receipt across retries and isolates accounts', async () => {
  vi.mocked(createImageUpload).mockResolvedValue(reservation(1))
  await upload()
  await upload()
  await upload({ userId: 12 })
  const calls = vi.mocked(createImageUpload).mock.calls
  expect(calls[0][1]).toBe(calls[1][1])
  expect(calls[2][1]).not.toBe(calls[0][1])
})

test('expired and terminal sessions can allocate a fresh receipt on explicit retry', async () => {
  vi.mocked(createImageUpload)
    .mockRejectedValueOnce(responseError(410, 'image_upload_expired'))
    .mockResolvedValueOnce(
      reservation(1, 'failed', 'image_validation_unavailable')
    )
    .mockResolvedValueOnce(reservation(1))
  await expect(upload()).rejects.toMatchObject({
    reason: 'expired',
    action: 'restart',
  })
  await expect(upload()).rejects.toMatchObject({
    reason: 'image_validation_unavailable',
    action: 'restart',
  })
  await expect(upload()).resolves.toMatchObject({ state: 'ready' })
  expect(
    new Set(vi.mocked(createImageUpload).mock.calls.map((entry) => entry[1]))
      .size
  ).toBe(3)
})

test.each([
  [
    'bad image',
    reservation(1, 'failed', 'image_validation_failed'),
    'validation_failed',
  ],
  ['mismatched hash', reservation(2), 'unavailable'],
] as const)('requires replacement for %s', async (_label, response, reason) => {
  vi.mocked(createImageUpload).mockResolvedValue(response)
  await expect(upload()).rejects.toMatchObject({ reason, action: 'replace' })
  expect(getImageUpload).not.toHaveBeenCalled()
  expect(puts).toHaveLength(0)
})

test('preserves detected formats on the affected row even after cleanup', async () => {
  const response = reservation(1, 'deleted', 'image_validation_failed')
  response.asset.image_error = {
    reason: 'reference_mime_mismatch',
    params: { declared: 'png', detected: 'jpeg' },
  }
  vi.mocked(createImageUpload).mockResolvedValueOnce(
    reservation(1, 'validating')
  )
  vi.mocked(getImageUpload).mockResolvedValueOnce(response)
  const { result } = renderHook(useImageDirectReferences, {
    initialProps: {
      enabled: true,
      userId: 11,
      files: [image(1)],
      fileIds: [1],
      metadata: [metadata(1)],
    },
  })
  await waitFor(() =>
    expect(result.current.rows.get(1)).toMatchObject({
      phase: 'failed',
      action: 'replace',
      error: 'validation_failed',
      imageError: response.asset.image_error,
    })
  )
  expect(result.current.ready).toBe(false)
})

test('a corrected format can be uploaded without reusing the failed receipt', async () => {
  const corrected = reservation(1)
  corrected.asset.mime_type = 'image/jpeg'
  vi.mocked(createImageUpload)
    .mockResolvedValueOnce(reservation(1, 'failed', 'image_validation_failed'))
    .mockResolvedValueOnce(corrected)
  await expect(upload()).rejects.toMatchObject({ action: 'replace' })
  const file = new File([image(1)], 'reference.jpg', { type: 'image/jpeg' })
  await expect(upload({ file })).resolves.toMatchObject({ state: 'ready' })
  const calls = vi.mocked(createImageUpload).mock.calls
  expect(calls[1][1]).not.toBe(calls[0][1])
})

test.each([
  ['image_dimensions_invalid', 'replace'],
  ['image_pixel_limit', 'replace'],
  ['image_size_limit', 'replace'],
  ['image_content_mismatch', 'restart'],
  ['image_read_failed', 'restart'],
] as const)(
  'keeps %s distinct from expiration during cleanup',
  async (reason, action) => {
    vi.mocked(createImageUpload).mockResolvedValueOnce(
      reservation(1, 'deleting', reason)
    )
    await expect(upload()).rejects.toMatchObject({ reason, action })
  }
)

test('rechecking validation only queries the affected ID and handles temporary unavailability', async () => {
  vi.mocked(getImageUpload).mockRejectedValueOnce(
    responseError(503, 'image_upload_unavailable')
  )
  await expect(upload({ assetId: 1, checkOnly: true })).rejects.toMatchObject({
    reason: 'validation_pending',
    action: 'check',
    assetId: 1,
  })
  await expect(upload({ assetId: 1, checkOnly: true })).resolves.toMatchObject({
    id: 1,
    state: 'ready',
  })
  expect(getImageUpload).toHaveBeenCalledTimes(2)
  expect(createImageUpload).not.toHaveBeenCalled()
  expect(puts).toHaveLength(0)
})

test('starts each ready reservation independently and preserves transfers while adding, sorting and removing rows', async () => {
  vi.mocked(createImageUpload).mockImplementation(async (request) =>
    reservation(Number(request.sha256[0]), 'pending_upload')
  )
  const files = [image(1), image(2), image(3)]
  const input = (ids: number[]) => ({
    enabled: true,
    userId: 11,
    fileIds: ids,
    files: ids.map((id) => files[id - 1]),
    metadata: ids.map(metadata),
  })
  const { result, rerender } = renderHook(useImageDirectReferences, {
    initialProps: input([1]),
  })
  await waitFor(() => expect(puts).toHaveLength(1))
  expect(result.current.rows.get(1)).toMatchObject({ phase: 'preparing' })
  act(() => puts[0].report(42))
  expect(result.current.rows.get(1)).toMatchObject({
    phase: 'uploading',
    progress: 42,
  })
  rerender(input([1, 2, 3]))
  await waitFor(() => expect(signImageUploadPart).toHaveBeenCalledTimes(3))
  await waitFor(() => expect(puts).toHaveLength(2))
  expect(puts[0].aborted).toBe(false)
  expect(createImageUpload).toHaveBeenCalledTimes(3)
  rerender(input([3, 2, 1]))
  expect(result.current.rows.get(1)).toMatchObject({
    phase: 'uploading',
    progress: 42,
  })
  expect(createImageUpload).toHaveBeenCalledTimes(3)
  const secondRow = Number(puts[1].url.split('/')[3])
  const retainedRow = secondRow === 2 ? 3 : 2
  rerender(input([retainedRow, 1]))
  await waitFor(() => expect(puts).toHaveLength(3))
  expect(puts[0].aborted).toBe(false)
  expect(puts[1].aborted).toBe(true)
  let respondToComplete!: (asset: ImageUploadReservation['asset']) => void
  vi.mocked(completeImageUpload).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        respondToComplete = resolve
      })
  )
  act(() => puts[0].complete())
  await waitFor(() =>
    expect(result.current.rows.get(1)).toEqual({
      phase: 'validating',
      assetId: 1,
    })
  )
  expect(result.current.assetIds).toEqual([])
  act(() => respondToComplete(reservation(1).asset))
  act(() => puts[2].complete())
  await waitFor(() => expect(result.current.assetIds).toEqual([retainedRow, 1]))
  expect(result.current.rows.has(secondRow)).toBe(false)
  expect(puts.map((part) => part.url)).toEqual([
    'https://example.invalid/1/1',
    `https://example.invalid/${secondRow}/1`,
    `https://example.invalid/${retainedRow}/1`,
  ])
})

test('a delayed second reservation does not block the first PUT', async () => {
  let release!: (value: ImageUploadReservation) => void
  vi.mocked(createImageUpload)
    .mockResolvedValueOnce(reservation(1, 'pending_upload'))
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          release = resolve
        })
    )
  const { result } = renderHook(useImageDirectReferences, {
    initialProps: {
      enabled: true,
      userId: 11,
      files: [image(1), image(2)],
      fileIds: [1, 2],
      metadata: [metadata(1), metadata(2)],
    },
  })
  await waitFor(() =>
    expect(puts.map((part) => part.url)).toEqual([
      'https://example.invalid/1/1',
    ])
  )
  expect(result.current.rows.get(2)).toEqual({
    phase: 'preparing',
    assetId: undefined,
  })
  act(() => release(reservation(2)))
  await waitFor(() =>
    expect(result.current.rows.get(2)).toEqual({ phase: 'ready', assetId: 2 })
  )
  act(() => puts[0].complete())
  await waitFor(() => expect(result.current.assetIds).toEqual([1, 2]))
})

test('late reservations cannot restore a deleted row or overwrite a new scope', async () => {
  let releaseOld!: (value: ImageUploadReservation) => void
  vi.mocked(createImageUpload)
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          releaseOld = resolve
        })
    )
    .mockResolvedValueOnce(reservation(1))
  const props = {
    enabled: true,
    userId: 11,
    scopeKey: 'model-a',
    files: [image(1)],
    fileIds: [1],
    metadata: [metadata(1)],
  }
  const { result, rerender } = renderHook(useImageDirectReferences, {
    initialProps: props,
  })
  await waitFor(() => expect(createImageUpload).toHaveBeenCalledTimes(1))
  rerender({
    ...props,
    scopeKey: 'model-b',
    files: [],
    fileIds: [],
    metadata: [],
  })
  rerender(props)
  await waitFor(() => expect(result.current.assetIds).toEqual([1]))
  await act(async () => releaseOld(reservation(1, 'pending_upload')))
  expect(vi.mocked(createImageUpload).mock.calls[0][2]?.aborted).toBe(true)
  expect(result.current.rows.get(1)).toEqual({ phase: 'ready', assetId: 1 })
  expect(puts).toHaveLength(0)
})

test('an expired reference leaves other rows available and requotes with the replacement asset ID', async () => {
  vi.mocked(createImageUpload)
    .mockResolvedValueOnce(reservation(1))
    .mockResolvedValueOnce(reservation(2))
    .mockResolvedValueOnce({
      ...reservation(1),
      asset: { ...reservation(1).asset, id: 3 },
    })
  const { result } = renderHook(useImageDirectReferences, {
    initialProps: {
      enabled: true,
      userId: 11,
      files: [image(1), image(2)],
      fileIds: [1, 2],
      metadata: [metadata(1), metadata(2)],
    },
  })
  await waitFor(() => expect(result.current.assetIds).toEqual([1, 2]))
  vi.mocked(getImageUpload).mockResolvedValueOnce(
    reservation(1, 'deleting', 'upload_expired')
  )
  act(() => result.current.reconcile([1]))
  expect(result.current.assetIds).toEqual([])
  await waitFor(() =>
    expect(result.current.rows.get(1)).toMatchObject({
      phase: 'failed',
      error: 'expired',
      action: 'restart',
    })
  )
  expect(result.current.rows.get(2)).toEqual({ phase: 'ready', assetId: 2 })
  expect(getImageUpload).toHaveBeenCalledExactlyOnceWith(
    1,
    expect.any(AbortSignal)
  )
  act(() => result.current.retry(1))
  await waitFor(() => expect(result.current.assetIds).toEqual([3, 2]))
  const calls = vi.mocked(createImageUpload).mock.calls
  expect(calls).toHaveLength(3)
  expect(calls[0][1]).not.toBe(calls[2][1])
})

test('distinguishes capacity from throttling and retries the same reservation', async () => {
  vi.mocked(createImageUpload)
    .mockRejectedValueOnce(responseError(429, 'image_upload_capacity'))
    .mockRejectedValueOnce(responseError(429, 'rate_limit'))
    .mockResolvedValueOnce(reservation(1))
  await expect(upload()).rejects.toMatchObject({
    reason: 'capacity',
    action: 'resume',
  })
  await expect(upload()).rejects.toMatchObject({
    reason: 'upload_failed',
    action: 'resume',
  })
  await expect(upload()).resolves.toMatchObject({ state: 'ready' })
  expect(
    new Set(vi.mocked(createImageUpload).mock.calls.map((call) => call[1])).size
  ).toBe(1)
})

test('retains the asset for retry when the validation queue is full', async () => {
  vi.mocked(createImageUpload).mockResolvedValue(
    reservation(1, 'pending_upload')
  )
  vi.mocked(listImageUploadParts).mockResolvedValue([
    { part_number: 1, size_bytes: 100, etag: 'stored-etag' },
  ])
  vi.mocked(completeImageUpload).mockRejectedValueOnce(
    responseError(429, 'image_upload_capacity')
  )
  await expect(upload()).rejects.toMatchObject({
    reason: 'capacity',
    action: 'resume',
    assetId: 1,
  })
  vi.mocked(getImageUpload).mockResolvedValueOnce(
    reservation(1, 'pending_upload')
  )
  await expect(upload({ assetId: 1 })).resolves.toMatchObject({
    state: 'ready',
  })
  expect(puts).toHaveLength(0)
  expect(createImageUpload).toHaveBeenCalledTimes(1)
})

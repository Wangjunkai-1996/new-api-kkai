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
import AwsS3, { type AwsS3Options } from '@uppy/aws-s3'
import Uppy from '@uppy/core'
import { isAxiosError } from 'axios'

import {
  completeImageUpload,
  createImageUpload,
  getImageUpload,
  getImageUploadErrorCode,
  listImageUploadParts,
  signImageUploadPart,
  type ImageReferenceAsset,
  type ImageUploadReservation,
} from './image-upload-api'
import type { ImageReferenceMetadata } from './types'

export type ImageUploadProgress = {
  phase: 'preparing' | 'uploading' | 'validating'
  progress?: number
  assetId?: number
}

export type ImageUploadAction = 'resume' | 'check' | 'replace' | 'restart'
export type ImageUploadFailure =
  | 'upload_failed'
  | 'capacity'
  | 'validation_pending'
  | 'validation_failed'
  | 'image_size_limit'
  | 'image_pixel_limit'
  | 'image_dimensions_invalid'
  | 'image_content_mismatch'
  | 'image_read_failed'
  | 'image_validation_unavailable'
  | 'invalid_upload_parts'
  | 'expired'
  | 'unavailable'

type UploadMeta = { assetId: number }
type UploadBody = { [key: string]: unknown; location: string }
type UploadReceipt = { key: string; expiresAt: number; assetId?: number }

export class ImageUploadError extends Error {
  constructor(
    readonly reason: ImageUploadFailure,
    readonly action: ImageUploadAction,
    readonly assetId?: number,
    readonly imageError?: ImageReferenceAsset['image_error']
  ) {
    super(reason)
  }
}

const uploadKey = (userId: number, reference: ImageReferenceMetadata): string =>
  `image-studio-upload:v1:${userId}:${reference.sha256}:${reference.size_bytes}`

function readReceipt(storageKey: string): UploadReceipt | undefined {
  try {
    const saved: unknown = JSON.parse(
      localStorage.getItem(storageKey) || 'null'
    )
    if (
      saved &&
      typeof saved === 'object' &&
      'key' in saved &&
      'expiresAt' in saved &&
      typeof saved.key === 'string' &&
      saved.key.length <= 128 &&
      typeof saved.expiresAt === 'number' &&
      saved.expiresAt > Date.now()
    ) {
      return {
        key: saved.key,
        expiresAt: saved.expiresAt,
        assetId:
          'assetId' in saved &&
          typeof saved.assetId === 'number' &&
          Number.isSafeInteger(saved.assetId) &&
          saved.assetId > 0
            ? saved.assetId
            : undefined,
      }
    }
  } catch {
    // Resume in the current page when browser storage is unavailable.
  }
}

function writeReceipt(storageKey: string, receipt: UploadReceipt): void {
  try {
    localStorage.setItem(storageKey, JSON.stringify(receipt))
  } catch {
    // The row still keeps its asset ID for in-page recovery.
  }
}

const validationDelay = (signal: AbortSignal): Promise<void> =>
  new Promise((resolve, reject) => {
    const abort = () => {
      clearTimeout(timer)
      reject(signal.reason)
    }
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', abort)
      resolve()
    }, 1500)
    signal.addEventListener('abort', abort, { once: true })
    if (signal.aborted) abort()
  })

let reservationQueue = Promise.resolve()
function reserveImageUpload(
  request: Parameters<typeof createImageUpload>[0],
  key: string,
  signal: AbortSignal
): Promise<ImageUploadReservation> {
  // The server serializes reservations under its storage-capacity lock.
  const reservation = reservationQueue.then(() => {
    signal.throwIfAborted()
    return new Promise<ImageUploadReservation>((resolve, reject) => {
      const abort = () => reject(signal.reason)
      signal.addEventListener('abort', abort, { once: true })
      void createImageUpload(request, key, signal)
        .then(resolve, reject)
        .finally(() => signal.removeEventListener('abort', abort))
    })
  })
  reservationQueue = reservation.then(
    () => undefined,
    () => undefined
  )
  return reservation
}

// Each row owns its Uppy instance. Only its actual PUTs use the shared slots.
const waitingForPart = new Set<() => void>()
let partsInFlight = 0
async function uploadPartWithSharedLimit(
  options: Parameters<typeof AwsS3.uploadPartBytes>[0]
): ReturnType<typeof AwsS3.uploadPartBytes> {
  options.signal?.throwIfAborted()
  await new Promise<void>((resolve, reject) => {
    const start = () => {
      waitingForPart.delete(start)
      options.signal?.removeEventListener('abort', cancel)
      partsInFlight += 1
      resolve()
    }
    const cancel = () => {
      waitingForPart.delete(start)
      reject(options.signal?.reason)
    }
    if (partsInFlight < 2) start()
    else {
      waitingForPart.add(start)
      options.signal?.addEventListener('abort', cancel, { once: true })
    }
  })
  try {
    options.signal?.throwIfAborted()
    const { signature } = options
    const expiresAt = 'expiresAt' in signature ? signature.expiresAt : undefined
    const expires =
      typeof expiresAt === 'number' ? expiresAt - Date.now() / 1000 : 0
    // Uppy recognizes this error and asks for a fresh signature.
    const expired = () =>
      Object.assign(new Error('Request has expired'), {
        source: { status: 403 },
      })
    if (expires <= 0) throw expired()
    const request = new AbortController()
    const abort = () => request.abort(options.signal?.reason)
    const deadline = setTimeout(() => request.abort(expired()), expires * 1000)
    options.signal?.addEventListener('abort', abort, { once: true })
    // Uppy leaves its PUT promise open if a succeeded response has no ETag.
    // A removed row or expired signature must still return its slot.
    try {
      return await new Promise((resolve, reject) => {
        request.signal.addEventListener(
          'abort',
          () => reject(request.signal.reason),
          { once: true }
        )
        void AwsS3.uploadPartBytes({
          ...options,
          signal: request.signal,
          signature: { ...signature, expires },
        }).then(resolve, reject)
      })
    } finally {
      clearTimeout(deadline)
      options.signal?.removeEventListener('abort', abort)
    }
  } finally {
    partsInFlight -= 1
    waitingForPart.values().next().value?.()
  }
}

function isUnavailableAsset(error: unknown): boolean {
  if (!isAxiosError(error)) return false
  const status = error.response?.status
  return (
    status === 401 ||
    status === 403 ||
    status === 404 ||
    getImageUploadErrorCode(error) === 'image_studio_resource_not_found'
  )
}

async function runMultipartUpload(input: {
  file: File
  assetId: number
  partSize: number
  onProgress: (progress: ImageUploadProgress) => void
  signal: AbortSignal
}): Promise<ImageReferenceAsset> {
  const { file, assetId, partSize, onProgress, signal } = input
  signal.throwIfAborted()
  const uppy = new Uppy<UploadMeta, UploadBody>({ autoProceed: false })
  let completed: ImageReferenceAsset | undefined
  let controlError: unknown
  let previousProgress = -1
  let completing = false
  const reportBytes = (uploaded: number): void => {
    const progress = Math.min(100, Math.floor((uploaded / file.size) * 100))
    if (completing || uploaded <= 0 || progress <= previousProgress) return
    previousProgress = progress
    onProgress({ phase: 'uploading', progress, assetId })
  }
  const options: AwsS3Options<UploadMeta, UploadBody> = {
    limit: 2,
    allowedMetaFields: [],
    shouldUseMultipart: true,
    getChunkSize: () => partSize,
    uploadPartBytes: uploadPartWithSharedLimit,
    createMultipartUpload: () => ({
      uploadId: String(assetId),
      key: String(assetId),
    }),
    signPart: async (_file, options) => {
      try {
        const signed = await signImageUploadPart(
          assetId,
          options.partNumber,
          options.signal
        )
        // The browser sets Content-Length from the signed part's Blob.
        const headers = Object.fromEntries(
          Object.entries(signed.headers).filter(
            ([key]) => key.toLowerCase() !== 'content-length'
          )
        )
        return {
          method: signed.method,
          url: signed.url,
          headers,
          expiresAt: signed.expires_at,
        }
      } catch (error) {
        controlError = error
        throw error
      }
    },
    listParts: async (_file, options) => {
      try {
        const parts = await listImageUploadParts(assetId, options.signal)
        const bytes = parts.reduce((sum, part) => sum + part.size_bytes, 0)
        if (bytes < file.size) reportBytes(bytes)
        return parts.map((part) => ({
          PartNumber: part.part_number,
          ETag: part.etag,
          Size: part.size_bytes,
        }))
      } catch (error) {
        controlError = error
        throw error
      }
    },
    completeMultipartUpload: async (_file, options) => {
      const parts = options.parts.map((part) => {
        if (!part.PartNumber || !part.ETag) {
          throw new ImageUploadError('upload_failed', 'resume', assetId)
        }
        return { part_number: part.PartNumber, etag: part.ETag }
      })
      completing = true
      onProgress({ phase: 'validating', assetId })
      try {
        completed = await completeImageUpload(assetId, parts, options.signal)
      } catch (error) {
        controlError = error
        throw error
      }
      return { location: `/api/image-studio/uploads/${assetId}` }
    },
    // Retain confirmed parts when the browser cancels an in-flight row.
    abortMultipartUpload: async () => undefined,
  }
  uppy.use(AwsS3<UploadMeta, UploadBody>, options)
  uppy.on('upload-progress', (_file, progress) =>
    reportBytes(progress.bytesUploaded)
  )
  const cancel = () => uppy.cancelAll()
  signal.addEventListener('abort', cancel, { once: true })
  try {
    const fileId = uppy.addFile({
      name: file.name,
      type: file.type,
      data: file,
      meta: { assetId },
    })
    uppy.setFileState(fileId, {
      s3Multipart: { uploadId: String(assetId), key: String(assetId) },
    } as Partial<ReturnType<typeof uppy.getFile>>)
    await uppy.upload()
    signal.throwIfAborted()
    if (completed) return completed
    if (getImageUploadErrorCode(controlError) === 'image_upload_capacity') {
      throw controlError
    }
    if (
      completing ||
      getImageUploadErrorCode(controlError) === 'image_upload_conflict'
    ) {
      // Complete can be accepted even if the HTTP response never arrives.
      return (await getImageUpload(assetId, signal)).asset
    }
    throw (
      controlError ?? new ImageUploadError('upload_failed', 'resume', assetId)
    )
  } finally {
    signal.removeEventListener('abort', cancel)
    uppy.destroy()
  }
}

export async function uploadImageReference(input: {
  userId: number
  file: File
  metadata: ImageReferenceMetadata
  assetId?: number
  checkOnly?: boolean
  onProgress: (progress: ImageUploadProgress) => void
  signal: AbortSignal
}): Promise<ImageReferenceAsset> {
  const { userId, file, metadata, checkOnly, onProgress, signal } = input
  const storageKey = uploadKey(userId, metadata)
  const saved = readReceipt(storageKey)
  const receipt = saved ?? {
    key: crypto.randomUUID(),
    expiresAt: Date.now() + 24 * 60 * 60 * 1000,
  }
  let assetId = input.assetId
  let validating = Boolean(checkOnly)
  const progress = (next: ImageUploadProgress) => {
    validating = next.phase === 'validating'
    onProgress({ ...next, assetId: next.assetId ?? assetId })
  }
  const failSession = (
    reason: ImageUploadFailure,
    action: 'restart' | 'replace' = 'restart',
    imageError?: ImageReferenceAsset['image_error']
  ): never => {
    const current = readReceipt(storageKey)
    if (
      current?.key === receipt.key &&
      (!assetId || !current.assetId || current.assetId === assetId)
    ) {
      try {
        localStorage.removeItem(storageKey)
      } catch {
        // The row can still recover when storage is blocked.
      }
    }
    throw new ImageUploadError(reason, action, assetId, imageError)
  }
  const requireUsableAsset = (asset: ImageReferenceAsset): void => {
    if (
      asset.id !== assetId ||
      asset.size_bytes !== file.size ||
      asset.sha256 !== metadata.sha256 ||
      asset.mime_type !== file.type
    ) {
      throw new ImageUploadError('unavailable', 'replace', assetId)
    }
    if (
      asset.state !== 'failed' &&
      asset.state !== 'deleting' &&
      asset.state !== 'deleted'
    ) {
      return
    }

    // Cleanup can finish before the first poll. Preserve the original failure.
    switch (asset.failure_reason) {
      case 'image_validation_failed':
        return failSession('validation_failed', 'replace', asset.image_error)
      case 'image_dimensions_invalid':
      case 'image_size_limit':
      case 'image_pixel_limit':
        return failSession(asset.failure_reason, 'replace')
      case 'image_read_failed':
      case 'image_validation_unavailable':
      case 'image_content_mismatch':
        return failSession(asset.failure_reason)
      case 'invalid_upload_manifest':
      case 'invalid_upload_parts':
      case 'upload_parts_changed':
        return failSession('invalid_upload_parts')
      case 'upload_expired':
        return failSession('expired')
      default:
        return failSession(
          asset.state === 'failed' ? 'validation_failed' : 'expired'
        )
    }
  }

  try {
    signal.throwIfAborted()
    let reservation: ImageUploadReservation
    if (assetId) {
      reservation = await getImageUpload(assetId, signal)
    } else {
      if (!saved) writeReceipt(storageKey, receipt)
      try {
        reservation = await reserveImageUpload(
          { ...metadata, mime_type: file.type },
          receipt.key,
          signal
        )
      } catch (error) {
        if (
          getImageUploadErrorCode(error) !== 'image_upload_conflict' ||
          !saved?.assetId
        ) {
          throw error
        }
        assetId = saved.assetId
        reservation = await getImageUpload(assetId, signal)
      }
      assetId ??= reservation.asset.id
      signal.throwIfAborted()
      // A successful reservation can be located by ID if its state later changes.
      const current = readReceipt(storageKey)
      if (current?.key === receipt.key) {
        writeReceipt(storageKey, { ...receipt, assetId })
      }
    }
    signal.throwIfAborted()
    let asset = reservation.asset
    requireUsableAsset(asset)
    if (asset.state === 'ready') return asset
    if (asset.state === 'pending_upload') {
      if (reservation.expires_at <= Date.now() / 1000) failSession('expired')
      if (file.size > reservation.max_size_bytes) {
        throw new ImageUploadError('image_size_limit', 'replace', assetId)
      }
      if (checkOnly) {
        throw new ImageUploadError('upload_failed', 'resume', assetId)
      }
      progress({ phase: 'preparing' })
      asset = await runMultipartUpload({
        file,
        assetId,
        partSize: reservation.part_size,
        onProgress: progress,
        signal,
      })
      requireUsableAsset(asset)
      if (asset.state === 'ready') return asset
      if (asset.state === 'pending_upload') {
        throw new ImageUploadError('upload_failed', 'resume', assetId)
      }
    }
    progress({ phase: 'validating' })
    const deadline = Date.now() + 10 * 60 * 1000
    while (true) {
      signal.throwIfAborted()
      asset = (await getImageUpload(assetId, signal)).asset
      requireUsableAsset(asset)
      if (asset.state === 'ready') return asset
      if (asset.state === 'pending_upload') {
        throw new ImageUploadError('upload_failed', 'resume', assetId)
      }
      if (Date.now() >= deadline) {
        throw new ImageUploadError('validation_pending', 'check', assetId)
      }
      await validationDelay(signal)
    }
  } catch (error) {
    signal.throwIfAborted()
    if (error instanceof ImageUploadError) throw error
    const code = getImageUploadErrorCode(error)
    if (code === 'image_upload_capacity') {
      throw new ImageUploadError('capacity', 'resume', assetId)
    }
    if (code === 'image_upload_expired') {
      failSession('expired')
    }
    if (isUnavailableAsset(error)) {
      throw new ImageUploadError('unavailable', 'replace', assetId)
    }
    if (validating && assetId) {
      throw new ImageUploadError('validation_pending', 'check', assetId)
    }
    throw new ImageUploadError('upload_failed', 'resume', assetId)
  }
}

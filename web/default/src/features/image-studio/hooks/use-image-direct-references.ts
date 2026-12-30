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
import { useCallback, useLayoutEffect, useMemo, useRef, useState } from 'react'

import type {
  ImageUploadAction,
  ImageUploadFailure,
  ImageUploadError,
  ImageUploadProgress,
} from '../image-upload'
import type { ImageReferenceMetadata } from '../types'

export type ImageDirectReferenceRow = {
  phase: ImageUploadProgress['phase'] | 'ready' | 'failed' | 'delayed'
  progress?: number
  assetId?: number
  action?: ImageUploadAction
  error?: ImageUploadFailure
  imageError?: ImageUploadError['imageError']
}

type UploadRow = {
  id: number
  scope: string
  file: File
  metadata: ImageReferenceMetadata
  duplicate: boolean
  state: ImageDirectReferenceRow
  attempt?: AbortController
}

type RowSnapshot = {
  scope: string
  file: File
  state: ImageDirectReferenceRow
}

const preparing: ImageDirectReferenceRow = { phase: 'preparing' }

export function useImageDirectReferences(input: {
  enabled: boolean
  userId: number
  files: readonly File[]
  metadata: readonly ImageReferenceMetadata[]
  fileIds: readonly number[]
  scopeKey?: string
}) {
  const { enabled, userId, files, fileIds, metadata, scopeKey } = input
  const scope = JSON.stringify([userId, enabled, scopeKey])
  const active = enabled && userId > 0
  const jobs = useRef(new Map<number, UploadRow>())
  const [snapshots, setSnapshots] = useState(new Map<number, RowSnapshot>())

  const publish = useCallback(() => {
    setSnapshots(
      new Map(
        Array.from(jobs.current, ([id, job]) => [
          id,
          { scope: job.scope, file: job.file, state: job.state },
        ])
      )
    )
  }, [])

  const start = useCallback(
    (job: UploadRow, action?: ImageUploadAction) => {
      if (job.attempt || action === 'replace') return
      const controller = new AbortController()
      job.attempt = controller
      const assetId = action === 'restart' ? undefined : job.state.assetId
      const checkOnly = action === 'check'
      job.state = { phase: checkOnly ? 'validating' : 'preparing', assetId }
      const current = () =>
        jobs.current.get(job.id) === job &&
        job.attempt === controller &&
        !controller.signal.aborted
      void import('../image-upload')
        .then(async ({ uploadImageReference, ImageUploadError }) => {
          if (!current()) return
          try {
            const asset = await uploadImageReference({
              userId,
              file: job.file,
              metadata: job.metadata,
              assetId,
              checkOnly,
              onProgress: (progress) => {
                if (!current()) return
                job.state = progress
                publish()
              },
              signal: controller.signal,
            })
            if (current()) job.state = { phase: 'ready', assetId: asset.id }
          } catch (error) {
            if (!current()) return
            const failure =
              error instanceof ImageUploadError ? error : undefined
            job.state = {
              phase: failure?.action === 'check' ? 'delayed' : 'failed',
              action: failure?.action ?? 'resume',
              error: failure?.reason ?? 'upload_failed',
              imageError: failure?.imageError,
              assetId: failure?.assetId ?? job.state.assetId,
              progress: job.state.progress,
            }
          }
        })
        .catch(() => {
          if (!current()) return
          job.state = {
            phase: checkOnly ? 'delayed' : 'failed',
            action: checkOnly ? 'check' : 'resume',
            error: checkOnly ? 'validation_pending' : 'upload_failed',
            assetId,
          }
        })
        .finally(() => {
          if (!current()) return
          job.attempt = undefined
          publish()
        })
    },
    [publish, userId]
  )

  useLayoutEffect(() => {
    const currentJobs = jobs.current
    return () => {
      for (const job of currentJobs.values()) job.attempt?.abort()
      currentJobs.clear()
    }
  }, [])

  useLayoutEffect(() => {
    const nextRows = new Map<number, Omit<UploadRow, 'state' | 'attempt'>>()
    if (
      active &&
      files.length === metadata.length &&
      files.length === fileIds.length
    ) {
      const contents = new Set<string>()
      for (const [index, file] of files.entries()) {
        const id = fileIds[index]
        const reference = metadata[index]
        const content = JSON.stringify([reference.sha256, reference.size_bytes])
        const duplicate = contents.has(content)
        contents.add(content)
        nextRows.set(id, { id, scope, file, metadata: reference, duplicate })
      }
    }
    let changed = false
    for (const [id, job] of jobs.current) {
      const next = nextRows.get(id)
      if (
        next &&
        next.scope === job.scope &&
        next.file === job.file &&
        next.metadata.sha256 === job.metadata.sha256 &&
        next.metadata.size_bytes === job.metadata.size_bytes &&
        next.duplicate === job.duplicate
      ) {
        continue
      }
      jobs.current.delete(id)
      job.attempt?.abort()
      changed = true
    }
    for (const [id, row] of nextRows) {
      if (jobs.current.has(id)) continue
      const job: UploadRow = { ...row, state: preparing }
      jobs.current.set(id, job)
      if (row.duplicate) {
        // The selector normally filters these before handing off to the uploader.
        job.state = {
          phase: 'failed',
          error: 'upload_failed',
          action: 'replace',
        }
      } else {
        start(job)
      }
      changed = true
    }
    if (changed) publish()
  }, [active, fileIds, files, metadata, publish, scope, start])

  const rows = useMemo(() => {
    const currentRows = new Map<number, ImageDirectReferenceRow>()
    if (!active) return currentRows
    for (const [index, id] of fileIds.entries()) {
      const snapshot = snapshots.get(id)
      currentRows.set(
        id,
        snapshot?.scope === scope && snapshot.file === files[index]
          ? snapshot.state
          : preparing
      )
    }
    return currentRows
  }, [active, fileIds, files, scope, snapshots])
  const readyIds = fileIds.flatMap((id) => {
    const state = rows.get(id)
    return state?.phase === 'ready' && state.assetId ? [state.assetId] : []
  })
  const ready =
    readyIds.length > 0 &&
    readyIds.length === files.length &&
    new Set(readyIds).size === readyIds.length
  // Keep the ordered ID list stable through progress updates.
  const readyKey = ready ? readyIds.join(',') : ''
  const assetIds = useMemo(
    () => (readyKey ? readyKey.split(',').map(Number) : []),
    [readyKey]
  )
  const retry = (id: number): void => {
    const job = jobs.current.get(id)
    const action = job?.state.action
    if (!job || !action || action === 'replace' || job.attempt) return
    start(job, action)
    publish()
  }
  const reconcile = useCallback(
    (knownAssetIds: readonly number[]) => {
      const wanted = new Set(knownAssetIds)
      let changed = false
      for (const job of jobs.current.values()) {
        if (job.state.phase === 'ready' && wanted.has(job.state.assetId ?? 0)) {
          start(job, 'check')
          changed = true
        }
      }
      if (changed) publish()
    },
    [publish, start]
  )
  return {
    rows,
    assetIds,
    ready,
    processing: [...rows.values()].some(
      (row) =>
        row.phase === 'preparing' ||
        row.phase === 'uploading' ||
        row.phase === 'validating'
    ),
    retry,
    reconcile,
  }
}

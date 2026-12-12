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
import { useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  getImageReferenceMetadata,
  ImageReferenceEmptyError,
  ImageReferenceTotalTooLargeError,
  ImageReferenceTooLargeError,
  validateImageReferenceBatchSizes,
} from '../image-reference-metadata'
import type { ImageReferenceMetadata } from '../types'

const IMAGE_REFERENCE_MIME_TYPES = new Set([
  'image/jpeg',
  'image/png',
  'image/webp',
])

type ReferenceReplacements = {
  limits?: ImageReferenceLimits
  onCommit?: () => void
  canCommit?: () => boolean
}

type ImageReferenceItem = {
  id: number
  file: File
  metadata?: ImageReferenceMetadata
}

type PreparedReference = ImageReferenceItem & {
  metadata: ImageReferenceMetadata
}

const EMPTY_REFERENCES: ImageReferenceItem[] = []

export type ImageReferencesController = {
  rows: { id: number; file: File; pending: boolean }[]
  files: File[]
  fileIds: number[]
  metadata: ImageReferenceMetadata[]
  processing: boolean
  error: string | null
  select: (files: readonly File[]) => Promise<void>
  replace: (
    files: readonly File[],
    options?: ReferenceReplacements
  ) => Promise<boolean>
  replaceAt: (id: number, files: readonly File[]) => Promise<boolean>
  removeRow: (id: number) => void
  moveRow: (id: number, offset: -1 | 1) => void
  clear: () => void
}

export type ImageReferenceLimits = {
  scopeKey: string
  maxReferenceImages: number
  maxReferenceBytes: number
  maxReferenceTotalBytes: number
}

function hasMetadata(item: ImageReferenceItem): item is PreparedReference {
  return item.metadata !== undefined
}

function referenceContentKey(metadata: ImageReferenceMetadata): string {
  return `${metadata.sha256}:${metadata.size_bytes}`
}

export function useImageReferences(
  limits: ImageReferenceLimits
): ImageReferencesController {
  const { t } = useTranslation()
  const [selection, setSelection] = useState({
    scopeKey: limits.scopeKey,
    items: EMPTY_REFERENCES,
  })
  const [replacing, setReplacing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const itemsRef = useRef<ImageReferenceItem[]>(EMPTY_REFERENCES)
  const activeScopeRef = useRef(limits.scopeKey)
  const scopeGenerationRef = useRef(0)
  const draftRevisionRef = useRef(0)
  const nextItemIdRef = useRef(1)
  const preparationRef = useRef(Promise.resolve())
  const replacementsRef = useRef(new Map<number | 'draft', symbol>())

  useLayoutEffect(() => {
    if (activeScopeRef.current !== limits.scopeKey) {
      activeScopeRef.current = limits.scopeKey
      itemsRef.current = EMPTY_REFERENCES
      replacementsRef.current.clear()
      // oxlint-disable-next-line react/set-state-in-effect -- Reset the local draft when its account or model scope changes.
      setSelection({ scopeKey: limits.scopeKey, items: EMPTY_REFERENCES })
      setReplacing(false)
      setError(null)
    }
    return () => {
      scopeGenerationRef.current += 1
    }
  }, [limits.scopeKey])

  const scopeMatches = selection.scopeKey === limits.scopeKey
  const items = scopeMatches ? selection.items : EMPTY_REFERENCES
  const rows = useMemo(
    () =>
      items.map(({ id, file, metadata }) => ({ id, file, pending: !metadata })),
    [items]
  )
  const prepared = useMemo(() => items.filter(hasMetadata), [items])
  const files = useMemo(() => prepared.map((item) => item.file), [prepared])
  const fileIds = useMemo(() => prepared.map((item) => item.id), [prepared])
  const metadata = useMemo(
    () => prepared.map((item) => item.metadata),
    [prepared]
  )

  const commit = (nextItems: ImageReferenceItem[]): void => {
    itemsRef.current = nextItems
    setSelection({ scopeKey: activeScopeRef.current, items: nextItems })
  }

  const clear = (): void => {
    scopeGenerationRef.current += 1
    replacementsRef.current.clear()
    commit(EMPTY_REFERENCES)
    setReplacing(false)
    setError(null)
  }

  const removeRow = (id: number): void => {
    if (!itemsRef.current.some((item) => item.id === id)) return
    draftRevisionRef.current += 1
    replacementsRef.current.delete(id)
    commit(itemsRef.current.filter((item) => item.id !== id))
    setReplacing(replacementsRef.current.size > 0)
    setError(null)
  }

  const moveRow = (id: number, offset: -1 | 1): void => {
    const index = itemsRef.current.findIndex((item) => item.id === id)
    const target = index + offset
    if (index < 0 || target < 0 || target >= itemsRef.current.length) return
    draftRevisionRef.current += 1
    const nextItems = [...itemsRef.current]
    const current = nextItems[index]
    nextItems[index] = nextItems[target]
    nextItems[target] = current
    commit(nextItems)
    setError(null)
  }

  const sizeError = (cause: unknown): string => {
    if (cause instanceof ImageReferenceEmptyError) {
      return t('imageStudio.referenceEmpty')
    }
    if (cause instanceof ImageReferenceTooLargeError) {
      return t('imageStudio.referenceTooLarge')
    }
    if (cause instanceof ImageReferenceTotalTooLargeError) {
      return t('imageStudio.referenceTotalTooLarge')
    }
    return t('imageStudio.referenceProcessingFailed')
  }

  const fits = (
    nextFiles: readonly File[],
    nextLimits: ImageReferenceLimits,
    retained: readonly ImageReferenceItem[] = []
  ): boolean => {
    if (nextFiles.some((file) => !IMAGE_REFERENCE_MIME_TYPES.has(file.type))) {
      setError(t('imageStudio.referenceTypeInvalid'))
      return false
    }
    if (nextFiles.length + retained.length > nextLimits.maxReferenceImages) {
      setError(
        t('imageStudio.referenceLimitExceeded', {
          count: nextLimits.maxReferenceImages,
        })
      )
      return false
    }
    try {
      validateImageReferenceBatchSizes(
        nextFiles,
        nextLimits.maxReferenceBytes,
        nextLimits.maxReferenceTotalBytes,
        retained.reduce((sum, item) => sum + item.file.size, 0)
      )
      return true
    } catch (cause) {
      setError(sizeError(cause))
      return false
    }
  }

  const prepare = <T>(read: () => Promise<T>): Promise<T> => {
    // Read one full-sized file at a time, including across concurrent selections.
    const operation = preparationRef.current.then(read)
    preparationRef.current = operation.then(
      () => undefined,
      () => undefined
    )
    return operation
  }

  const select = async (nextFiles: readonly File[]): Promise<void> => {
    if (nextFiles.length === 0) return
    if (!fits(nextFiles, limits)) return
    const additions = nextFiles.map((file) => ({
      id: nextItemIdRef.current++,
      file,
    }))
    const additionIds = new Set(additions.map((item) => item.id))
    const generation = scopeGenerationRef.current
    const isCurrent = () => scopeGenerationRef.current === generation
    draftRevisionRef.current += 1
    setError(null)
    commit([...itemsRef.current, ...additions])

    await prepare(async () => {
      if (!isCurrent()) return
      const preparedAdditions = new Map<number, PreparedReference>()
      try {
        for (const item of additions) {
          if (!itemsRef.current.some((row) => row.id === item.id)) continue
          try {
            const details = await getImageReferenceMetadata(
              item.file,
              limits.maxReferenceBytes
            )
            preparedAdditions.set(item.id, { ...item, metadata: details })
          } catch (cause) {
            if (itemsRef.current.some((row) => row.id === item.id)) throw cause
          }
          if (!isCurrent()) return
        }
        const activeItems = itemsRef.current
        if (!activeItems.some((item) => additionIds.has(item.id))) return
        const accepted = activeItems.filter(hasMetadata)
        const seen = new Set(
          accepted.map((item) => referenceContentKey(item.metadata))
        )
        const newFiles: File[] = []
        let duplicate = false
        for (const { id } of additions) {
          const item = preparedAdditions.get(id)
          if (!item || !activeItems.some((row) => row.id === id)) {
            preparedAdditions.delete(id)
            continue
          }
          const key = referenceContentKey(item.metadata)
          if (seen.has(key)) {
            duplicate = true
            preparedAdditions.delete(id)
            continue
          }
          seen.add(key)
          newFiles.push(item.file)
        }
        if (!fits(newFiles, limits, accepted)) preparedAdditions.clear()
        else if (duplicate) setError(t('This image has already been added.'))
        commit(
          activeItems.flatMap((item) => {
            if (!additionIds.has(item.id)) return [item]
            const preparedItem = preparedAdditions.get(item.id)
            return preparedItem ? [preparedItem] : []
          })
        )
      } catch (cause) {
        if (!isCurrent()) return
        const activeItems = itemsRef.current
        const retained = activeItems.filter((item) => !additionIds.has(item.id))
        if (retained.length === activeItems.length) return
        commit(retained)
        setError(sizeError(cause))
      }
    })
  }

  const replaceReferences = (
    nextFiles: readonly File[],
    target: number | 'draft',
    options: ReferenceReplacements = {}
  ): Promise<boolean> => {
    const nextLimits = options.limits ?? limits
    const single = target !== 'draft'
    if (
      (single &&
        (nextFiles.length !== 1 ||
          !itemsRef.current.some((item) => item.id === target))) ||
      !fits(nextFiles, nextLimits)
    ) {
      return Promise.resolve(false)
    }
    const generation = scopeGenerationRef.current
    const draftRevision = ++draftRevisionRef.current
    const request = Symbol()
    const isCurrent = () =>
      scopeGenerationRef.current === generation &&
      replacementsRef.current.get(target) === request
    const canCommit = () =>
      isCurrent() &&
      (single
        ? itemsRef.current.some((item) => item.id === target)
        : draftRevisionRef.current === draftRevision) &&
      options.canCommit?.() !== false
    replacementsRef.current.set(target, request)
    setReplacing(true)
    setError(null)

    return prepare(async () => {
      try {
        if (!canCommit()) return false
        const preparedItems: PreparedReference[] = []
        for (const file of nextFiles) {
          const details = await getImageReferenceMetadata(
            file,
            nextLimits.maxReferenceBytes
          )
          if (!canCommit()) return false
          preparedItems.push({
            id: nextItemIdRef.current++,
            file,
            metadata: details,
          })
        }

        const activeItems = itemsRef.current
        const remaining = single
          ? activeItems.filter(
              (item): item is PreparedReference =>
                item.id !== target && hasMetadata(item)
            )
          : EMPTY_REFERENCES
        const seen = new Set(
          remaining
            .filter(hasMetadata)
            .map((item) => referenceContentKey(item.metadata))
        )
        const unique = preparedItems.filter((item) => {
          const key = referenceContentKey(item.metadata)
          if (seen.has(key)) return false
          seen.add(key)
          return true
        })
        if (unique.length !== preparedItems.length) {
          setError(t('This image has already been added.'))
          if (single) return false
        }
        if (
          !fits(
            unique.map((item) => item.file),
            nextLimits,
            remaining
          )
        ) {
          return false
        }
        if (single) {
          commit(
            activeItems.map((item) => (item.id === target ? unique[0] : item))
          )
        } else {
          // Adopt the prepared model scope in the same commit as the form reset.
          activeScopeRef.current = nextLimits.scopeKey
          scopeGenerationRef.current += 1
          replacementsRef.current.clear()
          setReplacing(false)
          commit(unique)
          options.onCommit?.()
        }
        return true
      } catch (cause) {
        if (canCommit()) setError(sizeError(cause))
        return false
      } finally {
        if (isCurrent()) {
          replacementsRef.current.delete(target)
          setReplacing(replacementsRef.current.size > 0)
        }
      }
    })
  }

  return {
    rows,
    files,
    fileIds,
    metadata,
    processing: scopeMatches && (replacing || rows.some((row) => row.pending)),
    error: scopeMatches ? error : null,
    select,
    replace: (files, options) => replaceReferences(files, 'draft', options),
    replaceAt: (id, files) => replaceReferences(files, id),
    removeRow,
    moveRow,
    clear,
  }
}

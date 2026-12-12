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
import { act, renderHook } from '@testing-library/react'
import { describe, expect, test, vi } from 'vitest'

import {
  useImageReferences,
  type ImageReferenceLimits,
} from './use-image-references'

const limits: ImageReferenceLimits = {
  scopeKey: 'model-a',
  maxReferenceImages: 1,
  maxReferenceBytes: 32,
  maxReferenceTotalBytes: 32,
}
const image = (name: string, content = 'image'): File =>
  new File([content], name, { type: 'image/png' })

function holdImageRead(file: File) {
  let start!: () => void
  let resolve!: (bytes: ArrayBuffer) => void
  let reject!: (error: Error) => void
  const started = new Promise<void>((ready) => {
    start = ready
  })
  const done = new Promise<ArrayBuffer>((success, failure) => {
    resolve = success
    reject = failure
  })
  Object.defineProperty(file, 'arrayBuffer', {
    value: () => {
      start()
      return done
    },
  })
  return { started, resolve, reject }
}

describe('preparing and selecting reference images', () => {
  const multiLimits = { ...limits, maxReferenceImages: 2 }

  test('previews immediately and keeps metadata aligned when pending rows move', async () => {
    const { result } = renderHook(() => useImageReferences(multiLimits))
    const first = image('first.png', 'a')
    const second = image('second.png', 'bb')
    const read = holdImageRead(first)
    let selecting!: Promise<void>
    await act(async () => {
      selecting = result.current.select([first, second])
      await read.started
    })
    const [firstRow, secondRow] = result.current.rows
    expect(result.current.rows.map((row) => row.file)).toEqual([first, second])
    expect(result.current.rows.every((row) => row.pending)).toBe(true)
    expect(result.current.files).toEqual([])
    expect(result.current.metadata).toEqual([])

    act(() => result.current.moveRow(secondRow.id, -1))
    await act(async () => {
      read.resolve(new TextEncoder().encode('a').buffer)
      await selecting
    })
    expect(result.current.files).toEqual([second, first])
    expect(result.current.fileIds).toEqual([secondRow.id, firstRow.id])
    expect(result.current.metadata.map((item) => item.size_bytes)).toEqual([
      2, 1,
    ])
    expect(result.current.processing).toBe(false)
  })

  test('deduplicates before remaining capacity checks and rejects an over-limit batch atomically', async () => {
    const { result } = renderHook(() => useImageReferences(multiLimits))
    const first = image('first.png', 'a')
    const second = image('second.png', 'b')
    const third = image('third.png', 'c')
    await act(() => result.current.select([first]))
    const [firstId] = result.current.fileIds
    await act(() => result.current.select([second, third]))
    expect(result.current.files).toEqual([first])
    expect(result.current.error).toContain('referenceLimitExceeded')

    await act(() => result.current.select([image('copy.png', 'a'), second]))
    expect(result.current.files).toEqual([first, second])
    expect(result.current.fileIds[0]).toBe(firstId)
    expect(result.current.error).toBe('This image has already been added.')
  })

  test('previews a second batch while the first prepares and checks its capacity after deduplication', async () => {
    const { result } = renderHook(() => useImageReferences(multiLimits))
    const first = image('first.png', 'a')
    const second = image('second.png', 'b')
    const duplicate = image('copy.png', 'a')
    const read = holdImageRead(first)
    let firstSelection!: Promise<void>
    let secondSelection!: Promise<void>
    await act(async () => {
      firstSelection = result.current.select([first])
      await read.started
      secondSelection = result.current.select([duplicate, second])
    })
    expect(result.current.rows.map((row) => row.file)).toEqual([
      first,
      duplicate,
      second,
    ])
    await act(async () => {
      read.resolve(new TextEncoder().encode('a').buffer)
      await firstSelection
      await secondSelection
    })
    expect(result.current.files).toEqual([first, second])
    expect(result.current.error).toBe('This image has already been added.')
  })

  test('removing a preparing image preserves other pending additions through a read failure', async () => {
    const { result } = renderHook(() => useImageReferences(multiLimits))
    const dropping = image('dropping.png', 'a')
    const retained = image('retained.png', 'b')
    const read = holdImageRead(dropping)
    let selecting!: Promise<void>
    await act(async () => {
      selecting = result.current.select([dropping, retained])
      await read.started
    })
    const [droppingRow, retainedRow] = result.current.rows
    act(() => result.current.removeRow(droppingRow.id))
    await act(async () => {
      read.reject(new Error('Read stopped after removal'))
      await selecting
    })
    expect(result.current.fileIds).toEqual([retainedRow.id])
    expect(result.current.files).toEqual([retained])
    expect(result.current.error).toBeNull()
  })

  test('rejects an old result after leaving and returning to the same scope', async () => {
    const { result, rerender } = renderHook(
      (value: ImageReferenceLimits) => useImageReferences(value),
      { initialProps: limits }
    )
    const file = image('old.png')
    const read = holdImageRead(file)
    let selecting!: Promise<void>
    await act(async () => {
      selecting = result.current.select([file])
      await read.started
    })
    rerender({ ...limits, scopeKey: 'model-b' })
    rerender(limits)
    await act(async () => {
      read.resolve(new TextEncoder().encode('image').buffer)
      await selecting
    })
    expect(result.current.rows).toEqual([])
    expect(result.current.files).toEqual([])
    expect(result.current.error).toBeNull()
  })

  test('replaces only the target at capacity and keeps it if replacement duplicates another row', async () => {
    const { result } = renderHook(() => useImageReferences(multiLimits))
    const first = image('first.png', 'first')
    const second = image('second.png', 'second')
    await act(() => result.current.select([first, second]))
    const [firstId, secondId] = result.current.fileIds
    await act(async () => {
      expect(
        await result.current.replaceAt(firstId, [image('copy.png', 'second')])
      ).toBe(false)
    })
    expect(result.current.files).toEqual([first, second])
    const replacement = image('replacement.png', 'replacement')
    await act(async () => {
      expect(await result.current.replaceAt(firstId, [replacement])).toBe(true)
    })
    expect(result.current.files).toEqual([replacement, second])
    expect(result.current.fileIds[0]).not.toBe(firstId)
    expect(result.current.fileIds[1]).toBe(secondId)
  })

  test('does not replace a row that the current selection discards while preparing', async () => {
    const { result } = renderHook(() => useImageReferences(multiLimits))
    const first = image('first.png', 'a')
    await act(() => result.current.select([first]))
    const copy = image('copy.png', 'a')
    const read = holdImageRead(copy)
    let selecting!: Promise<void>
    await act(async () => {
      selecting = result.current.select([copy])
      await read.started
    })
    const [, copyRow] = result.current.rows
    await act(async () => {
      const replacing = result.current.replaceAt(copyRow.id, [
        image('replacement.png', 'b'),
      ])
      read.resolve(new TextEncoder().encode('a').buffer)
      await selecting
      expect(await replacing).toBe(false)
    })
    expect(result.current.files).toEqual([first])
    expect(result.current.processing).toBe(false)
  })
})

describe('atomic reference replacement', () => {
  test('replaces a full reference set without appending and keeps it when validation fails', async () => {
    const { result } = renderHook(() => useImageReferences(limits))
    const original = image('original.png')
    await act(() => result.current.select([original]))
    const replacement = image('finished.png')
    const onCommit = vi.fn()
    await act(async () =>
      expect(await result.current.replace([replacement], { onCommit })).toBe(
        true
      )
    )
    expect(result.current.files).toEqual([replacement])
    expect(onCommit).toHaveBeenCalledOnce()
    const committedIds = result.current.fileIds
    await act(async () =>
      expect(
        await result.current.replace([image('empty.png', '')], { onCommit })
      ).toBe(false)
    )
    expect(result.current.files).toEqual([replacement])
    expect(result.current.fileIds).toEqual(committedIds)
    expect(onCommit).toHaveBeenCalledOnce()
    expect(result.current.error).not.toBeNull()
  })

  test('adopts a prepared model scope in the same commit without clearing the new files', async () => {
    const { result, rerender } = renderHook(
      (value: ImageReferenceLimits) => useImageReferences(value),
      { initialProps: limits }
    )
    const target = { ...limits, scopeKey: 'model-b', maxReferenceImages: 2 }
    const replacement = image('finished.png')
    await act(async () => {
      expect(
        await result.current.replace([replacement], {
          limits: target,
          onCommit: () => rerender(target),
        })
      ).toBe(true)
    })
    expect(result.current.files).toEqual([replacement])
    expect(result.current.processing).toBe(false)
  })

  test('does not commit a prepared image after the editor revision becomes stale', async () => {
    const { result } = renderHook(() => useImageReferences(limits))
    const original = image('original.png')
    await act(() => result.current.select([original]))
    const onCommit = vi.fn()
    await act(async () => {
      expect(
        await result.current.replace([image('finished.png')], {
          canCommit: () => false,
          onCommit,
        })
      ).toBe(false)
    })
    expect(result.current.files).toEqual([original])
    expect(onCommit).not.toHaveBeenCalled()
    expect(result.current.processing).toBe(false)
  })

  test('rejects a pending replacement when the model scope changes', async () => {
    const { result, rerender } = renderHook(
      (value: ImageReferenceLimits) => useImageReferences(value),
      { initialProps: limits }
    )
    let finish: ((data: ArrayBuffer) => void) | undefined
    const candidate = image('finished.png')
    Object.defineProperty(candidate, 'arrayBuffer', {
      value: () =>
        new Promise<ArrayBuffer>((resolve) => {
          finish = resolve
        }),
    })
    const onCommit = vi.fn()
    let pending: Promise<boolean> | undefined
    act(() => {
      pending = result.current.replace([candidate], { onCommit })
    })
    rerender({ ...limits, scopeKey: 'another-model' })
    await act(async () => {
      finish?.(new TextEncoder().encode('image').buffer)
      expect(await pending).toBe(false)
    })
    expect(result.current.files).toEqual([])
    expect(onCommit).not.toHaveBeenCalled()
    expect(result.current.processing).toBe(false)
  })
})

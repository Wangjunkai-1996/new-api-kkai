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
import { useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { ChevronDown, Lightbulb, LoaderCircle } from 'lucide-react'
import { useReducedMotion } from 'motion/react'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { getServerErrorStatus } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'
import {
  readImageStudioSelection,
  saveImageStudioSelection,
} from '@/stores/image-studio-selection-store'

import '@/styles/image-create.css'

import {
  ImageComposer,
  type ImageComposerActivity,
  type ImageComposerLoadRequest,
  type ImageComposerSubmissionSnapshot,
} from './components/image-composer'
import { ImageCreationResults } from './components/image-creation-results'
import { ImageSampleGallery } from './components/image-sample-gallery'
import { ImageStudioNav } from './components/image-studio-nav'
import { useImageTokenGate } from './hooks/use-image-token-gate'
import {
  getImageOutputReference,
  ImageOutputReferenceError,
} from './image-output-reference'
import {
  imageGenerationInputQueryOptions,
  imageGenerationQueryOptions,
  useImageSample,
  useImageSessionGenerations,
  useRecentImageGenerations,
} from './queries'
import type { ImageAsset, ImageGeneration, ImageSample } from './types'

export function ImageCreatePage(props: { initialSampleId?: number }) {
  const userId = useAuthStore((state) => state.auth.user?.id ?? 0)
  return <ImageCreationWorkbench key={userId} {...props} userId={userId} />
}

function ImageCreationWorkbench(props: {
  initialSampleId?: number
  userId: number
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const reduceMotion = useReducedMotion()
  const tokenGate = useImageTokenGate()
  const sampleQuery = useImageSample(props.initialSampleId, tokenGate.tokenId)
  const [selectedSampleId, setSelectedSampleId] = useState<number>()
  const [loadRequest, setLoadRequest] = useState<ImageComposerLoadRequest>()
  const [selection, setSelection] = useState(() =>
    readImageStudioSelection(props.userId)
  )
  const [sessionIds, setSessionIds] = useState<number[]>(() =>
    selection.selectedId ? [selection.selectedId] : []
  )
  const [submittedCreation, setSubmittedCreation] = useState<{
    id: number
    previousId?: number
    previousAssetId?: number
  }>()
  const [previousHost, setPreviousHost] = useState<HTMLDivElement | null>(null)
  const placePreviousEntry = useCallback((host: HTMLDivElement | null) => {
    if (!host) return
    // At the workbench's single-column breakpoint the host collapses. Keep one
    // authorized thumbnail in the results column there, including with an open sidebar.
    setPreviousHost(host.clientWidth > 0 ? host : null)
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(([entry]) => {
      setPreviousHost(entry.contentRect.width > 0 ? host : null)
    })
    observer.observe(host)
    return () => observer.disconnect()
  }, [])
  const selectedId = selection.selectedId
  const selectedAssetId = selection.selectedAssetId
  const [activity, setActivity] = useState<ImageComposerActivity>({
    phase: 'idle',
  })
  const [pendingLoad, setPendingLoad] = useState(false)
  const [loadError, setLoadError] = useState<string>()
  const [samplesOpen, setSamplesOpen] = useState(!selection.selectedId)
  const revision = useRef(0)
  const editorRevision = useRef(0)
  const lastInitialSampleId = useRef<number | undefined>(undefined)
  const alive = useRef(true)
  const editController = useRef<AbortController | null>(null)
  const settingsRef = useRef<HTMLDivElement>(null)
  const resultsRef = useRef<HTMLDivElement>(null)
  const samplesRef = useRef<HTMLElement>(null)
  const recentQuery = useRecentImageGenerations()
  const queries = useImageSessionGenerations(sessionIds)
  const unavailableIds = new Set(
    queries.flatMap((query, index) =>
      isAxiosError(query.error) &&
      [404, 410].includes(query.error.response?.status ?? 0)
        ? [sessionIds[index]]
        : []
    )
  )
  const generations = new Map(
    recentQuery.data?.items.map((item) => [item.id, item]) ?? []
  )
  for (const query of queries) {
    if (!query.data) continue
    const current = generations.get(query.data.id)
    // A list request may finish later while carrying an older task snapshot.
    if (
      current &&
      current.status !== 'submitting' &&
      query.data.status === 'submitting'
    ) {
      continue
    }
    if (
      !current ||
      (current.status === 'submitting' && query.data.status !== 'submitting') ||
      query.dataUpdatedAt >= recentQuery.dataUpdatedAt
    ) {
      generations.set(query.data.id, query.data)
    }
  }
  const history = [...generations.values()]
    .filter((item) => !unavailableIds.has(item.id))
    .sort(
      (left, right) => right.created_at - left.created_at || right.id - left.id
    )
  const generation = history.find((item) => item.id === selectedId)
  const selectedQuery = queries[sessionIds.indexOf(selectedId ?? 0)]
  const selectionUnavailable =
    selectedId !== undefined && unavailableIds.has(selectedId)
  const latestId = history[0]?.id
  const restoring =
    !generation &&
    activity.phase === 'idle' &&
    (selectedQuery?.isLoading || recentQuery.isLoading)
  const retainedPrevious =
    submittedCreation?.id === selectedId ? submittedCreation : undefined
  const previousGeneration =
    history.find((item) => item.id === retainedPrevious?.previousId) ??
    history.find(
      (item) =>
        item.id !== selectedId &&
        (item.status === 'succeeded' || item.status === 'partial') &&
        item.assets.some((asset) => asset.state === 'ready')
    )

  if (
    (!selectedId || (selectionUnavailable && recentQuery.isSuccess)) &&
    selectedId !== latestId
  ) {
    setSelection({ selectedId: latestId })
    if (latestId) {
      setSessionIds((ids) =>
        [latestId, ...ids.filter((id) => id !== latestId)].slice(0, 24)
      )
    }
  }

  useEffect(() => {
    saveImageStudioSelection(props.userId, selection)
  }, [props.userId, selection])

  useEffect(() => {
    alive.current = true
    return () => {
      alive.current = false
      revision.current += 1
      editController.current?.abort()
    }
  }, [])

  const selectSample = useCallback((sample: ImageSample): void => {
    editController.current?.abort()
    const nextRevision = ++revision.current
    setPendingLoad(false)
    setLoadError(undefined)
    setLoadRequest({ kind: 'sample', revision: nextRevision, sample })
  }, [])

  useEffect(() => {
    const sample = sampleQuery.data
    if (sample && lastInitialSampleId.current !== sample.id) {
      lastInitialSampleId.current = sample.id
      selectSample(sample)
    }
  }, [sampleQuery.data, selectSample])

  const submitted = (
    result: ImageGeneration,
    submission?: ImageComposerSubmissionSnapshot
  ): void => {
    if (!alive.current) return
    if (submission && result.id !== selectedId) {
      const currentHasResult = generation?.assets.some(
        (asset) => asset.state === 'ready'
      )
      setSubmittedCreation({
        id: result.id,
        previousId: currentHasResult ? selectedId : previousGeneration?.id,
        previousAssetId: currentHasResult
          ? selectedAssetId
          : retainedPrevious?.previousAssetId,
      })
    }
    setActivity({ phase: 'idle' })
    queryClient.setQueryData(
      imageGenerationQueryOptions(props.userId, result.id).queryKey,
      result
    )
    setSessionIds((ids) =>
      [result.id, ...ids.filter((id) => id !== result.id)].slice(0, 24)
    )
    setSelection({ selectedId: result.id })
    setSamplesOpen(false)
    resultsRef.current?.scrollIntoView?.({
      block: 'nearest',
      behavior: reduceMotion ? 'instant' : 'smooth',
    })
  }

  const regenerate = async (source: ImageGeneration): Promise<void> => {
    editController.current?.abort()
    const loadRevision = ++revision.current
    setPendingLoad(true)
    setLoadError(undefined)
    try {
      const input = await queryClient.fetchQuery(
        imageGenerationInputQueryOptions(props.userId, source.id)
      )
      if (!alive.current || revision.current !== loadRevision) return
      setLoadRequest({
        kind: 'regenerate',
        revision: loadRevision,
        generation: source,
        input,
      })
    } catch {
      if (alive.current && revision.current === loadRevision) {
        setLoadError('Unable to load the original generation settings.')
      }
    } finally {
      if (alive.current && revision.current === loadRevision) {
        setPendingLoad(false)
      }
    }
  }

  const editAsset = async (
    asset: ImageAsset,
    source: ImageGeneration
  ): Promise<void> => {
    editController.current?.abort()
    const controller = new AbortController()
    editController.current = controller
    const loadRevision = ++revision.current
    const requestedEditorRevision = editorRevision.current
    setPendingLoad(true)
    setLoadError(undefined)
    try {
      const capability = tokenGate.capability
      if (!capability) {
        throw new ImageOutputReferenceError('image_reference_invalid')
      }
      const file = await getImageOutputReference(
        asset,
        {
          maxBytes: capability.max_reference_bytes,
          maxTotalBytes: capability.max_reference_total_bytes,
        },
        controller.signal
      )
      if (!alive.current || revision.current !== loadRevision) return
      setLoadRequest({
        kind: 'edit-output',
        revision: loadRevision,
        file,
        generation: source,
        assetId: asset.id,
        expectedEditorRevision: requestedEditorRevision,
      })
    } catch (error) {
      if (
        !alive.current ||
        controller.signal.aborted ||
        revision.current !== loadRevision
      ) {
        return
      }
      let message =
        'Unable to prepare this image for editing. Your draft has been kept.'
      if (error instanceof ImageOutputReferenceError) {
        switch (error.code) {
          case 'image_edit_source_timeout':
            message =
              'Loading the original image timed out. Your draft has been kept.'
            break
          case 'image_asset_too_large':
          case 'image_reference_invalid':
          case 'invalid_image_asset':
            message =
              'This image cannot be used as a reference. Check its format and size.'
            break
          case 'image_asset_access_denied':
          case 'image_studio_resource_not_found':
            message = 'This image is no longer available for editing.'
            break
        }
      }
      setLoadError(message)
    } finally {
      if (alive.current && revision.current === loadRevision) {
        setPendingLoad(false)
      }
    }
  }

  const loadSettled = useCallback(
    (loadRevision: number, accepted: boolean): void => {
      if (loadRequest?.revision !== loadRevision) return
      if (accepted && loadRequest.kind === 'sample') {
        setSelectedSampleId(loadRequest.sample.id)
      }
      setLoadRequest(undefined)
      if (accepted) {
        settingsRef.current?.scrollIntoView?.({ block: 'nearest' })
      }
    },
    [loadRequest]
  )

  return (
    <main
      id='content'
      className='image-creation-workbench flex size-full min-h-0 flex-col overflow-hidden'
    >
      <ImageStudioNav />
      <div className='image-create-main'>
        <div className='image-create-pagebar'>
          <div>
            <p className='image-create-eyebrow'>
              {t('A LITTLE IDEA. ENDLESS POSSIBILITIES.')}
            </p>
            <h2>{t('Give every idea a next step.')}</h2>
          </div>
          <Button
            type='button'
            variant='ghost'
            className='image-create-button image-create-jump'
            onClick={() => {
              setSamplesOpen(true)
              samplesRef.current?.scrollIntoView?.({
                behavior: reduceMotion ? 'instant' : 'smooth',
              })
            }}
          >
            {t('Find inspiration')}
          </Button>
        </div>
        {sampleQuery.isError && (
          <Alert variant='destructive'>
            <AlertDescription>
              {t('imageStudio.samplesFailed')}
              <Button
                variant='ghost'
                onClick={() => void sampleQuery.refetch()}
              >
                {t('Retry')}
              </Button>
            </AlertDescription>
          </Alert>
        )}
        <div className='image-create-layout'>
          <div ref={settingsRef} className='image-create-settings'>
            <Button
              type='button'
              variant='ghost'
              className='image-create-mobile-jump'
              onClick={() =>
                resultsRef.current?.scrollIntoView?.({
                  behavior: reduceMotion ? 'instant' : 'smooth',
                  block: 'start',
                })
              }
            >
              {t('View results')}
              <ChevronDown aria-hidden='true' />
            </Button>
            <ImageComposer
              presentation='workbench'
              tokenGate={tokenGate}
              loadRequest={loadRequest}
              onLoadRequestSettled={loadSettled}
              onEditorRevisionChange={(value) => {
                editorRevision.current = value
              }}
              onActivityChange={setActivity}
              onSubmitted={submitted}
            />
            <div
              ref={placePreviousEntry}
              className='image-darkroom-previous-host'
            />
          </div>
          <div ref={resultsRef} className='image-create-output'>
            <Button
              type='button'
              variant='ghost'
              className='image-create-mobile-jump'
              onClick={() =>
                settingsRef.current?.scrollIntoView?.({
                  behavior: reduceMotion ? 'instant' : 'smooth',
                  block: 'start',
                })
              }
            >
              {t('Back to settings')}
              <ChevronDown aria-hidden='true' className='rotate-180' />
            </Button>
            {loadError && (
              <Alert variant='destructive' className='image-create-load-error'>
                <AlertDescription>{t(loadError)}</AlertDescription>
              </Alert>
            )}
            {pendingLoad && (
              <p className='image-create-loading' role='status'>
                <LoaderCircle
                  aria-hidden='true'
                  className='animate-spin motion-reduce:animate-none'
                />
                {t('Preparing your settings...')}
              </p>
            )}
            {recentQuery.isError && !selectedQuery?.isError && (
              <Alert variant='destructive'>
                <AlertDescription>
                  {getServerErrorStatus(recentQuery.error) === 429
                    ? t(
                        'Status could not be refreshed. Please check again later.'
                      )
                    : t('imageStudio.libraryFailed')}
                  <Button
                    variant='ghost'
                    onClick={() => void recentQuery.refetch()}
                  >
                    {t('Retry')}
                  </Button>
                </AlertDescription>
              </Alert>
            )}
            {selectedQuery?.isError && !selectionUnavailable && (
              <Alert variant='destructive'>
                <AlertDescription>
                  {getServerErrorStatus(selectedQuery.error) === 429
                    ? t(
                        'Status could not be refreshed. Please check again later.'
                      )
                    : t(
                        'Unable to refresh this generation. Your images have been kept.'
                      )}
                  <Button
                    variant='ghost'
                    onClick={() => void selectedQuery.refetch()}
                  >
                    {t('Retry')}
                  </Button>
                </AlertDescription>
              </Alert>
            )}
            {restoring ? (
              <p className='image-create-loading' role='status'>
                <LoaderCircle aria-hidden='true' className='animate-spin' />
                {t('Loading...')}
              </p>
            ) : (
              <ImageCreationResults
                generation={generation}
                previousGeneration={previousGeneration}
                previousHost={previousHost}
                previousAssetId={retainedPrevious?.previousAssetId}
                submittedGenerationId={submittedCreation?.id}
                history={history}
                selectedAssetId={selectedAssetId}
                activity={activity}
                pendingEdit={pendingLoad}
                checkingStatus={
                  selectedQuery?.isFetching || recentQuery.isFetching
                }
                onSelectGeneration={(id) => {
                  if (id !== selectedId) setSubmittedCreation(undefined)
                  setSessionIds((ids) =>
                    [id, ...ids.filter((item) => item !== id)].slice(0, 24)
                  )
                  setSelection({ selectedId: id })
                }}
                onSelectAsset={(id) =>
                  setSelection((current) => ({
                    ...current,
                    selectedAssetId: id,
                  }))
                }
                onRegenerate={(source) => void regenerate(source)}
                onEditAsset={(asset, source) => void editAsset(asset, source)}
                onCheckStatus={() =>
                  void (selectedQuery ?? recentQuery).refetch()
                }
                onExploreSamples={() => {
                  setSamplesOpen(true)
                  samplesRef.current?.scrollIntoView?.({ block: 'nearest' })
                }}
              />
            )}
            <section ref={samplesRef} className='image-create-inspiration'>
              <Button
                type='button'
                variant='ghost'
                className='image-create-inspiration-toggle'
                aria-expanded={samplesOpen}
                aria-controls='image-create-samples'
                onClick={() => setSamplesOpen((open) => !open)}
              >
                <Lightbulb aria-hidden='true' />
                {t('imageStudio.inspiration')}
                <ChevronDown aria-hidden='true' />
              </Button>
              {samplesOpen && (
                <div id='image-create-samples'>
                  <ImageSampleGallery
                    tokenId={tokenGate.tokenId}
                    selectedSampleId={selectedSampleId}
                    onSelect={selectSample}
                  />
                </div>
              )}
            </section>
          </div>
        </div>
      </div>
    </main>
  )
}

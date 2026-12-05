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
import {
  ChevronDown,
  CircleAlert,
  Clock3,
  Download,
  ImageIcon,
  ImagePlus,
  Lightbulb,
  Maximize2,
  RotateCw,
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { useMediaQuery } from '@/hooks/use-media-query'
import { toIntlLocale } from '@/i18n/languages'
import { formatBillingCurrencyFromUSD } from '@/lib/currency'
import { signedStudioMediaUrl, useStudioMediaUrls } from '@/lib/studio-media'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { isImageGenerationCheckingOutcome } from '../image-domain'
import { getImageGenerationErrorKey } from '../image-generation-error'
import type { ImageAsset, ImageGeneration } from '../types'
import { CreationImage } from './creation-image'
import { ImageLightField } from './image-darkroom'
import { ImageGenerationNotice } from './image-generation-notice'
import type { ImageLightFieldState } from './image-light-field'
import { ImageRequestId } from './image-request-id'

import './image-creation-results.css'

export type ImageCreationResultsProps = {
  generation?: ImageGeneration
  previousGeneration?: ImageGeneration
  previousAssetId?: number
  previousHost?: HTMLDivElement | null
  submittedGenerationId?: number
  history: ImageGeneration[]
  selectedAssetId?: number
  onSelectGeneration: (id: number) => void
  onSelectAsset: (id: number) => void
  onRegenerate: (generation: ImageGeneration) => void
  onEditAsset: (asset: ImageAsset, generation: ImageGeneration) => void
  onCheckStatus: (generation: ImageGeneration) => void
  onExploreSamples?: () => void
  pendingEdit?: boolean
  checkingStatus?: boolean
  activity?: {
    phase: 'idle' | 'preparing' | 'uploading' | 'validating' | 'submitting'
    progress?: number
  }
}

function GenerationClock(props: { startedAt?: number }) {
  const { t } = useTranslation()
  const [openedAt] = useState(() => Date.now())
  const [now, setNow] = useState(openedAt)
  useEffect(() => {
    let timer: ReturnType<typeof setInterval> | undefined
    const update = () => {
      clearInterval(timer)
      if (!document.hidden) {
        setNow(Date.now())
        timer = setInterval(() => setNow(Date.now()), 1000)
      }
    }
    update()
    document.addEventListener('visibilitychange', update)
    return () => {
      clearInterval(timer)
      document.removeEventListener('visibilitychange', update)
    }
  }, [])
  const start = props.startedAt ? props.startedAt * 1000 : openedAt
  const seconds = Math.max(0, Math.floor((now - start) / 1000))
  const time = [Math.floor(seconds / 60), seconds % 60]
    .map((value) => String(value).padStart(2, '0'))
    .join(':')
  return (
    <span
      className='image-darkroom-clock'
      role='timer'
      aria-label={t('Generation elapsed time')}
    >
      <Clock3 aria-hidden='true' />
      {time}
    </span>
  )
}

export function ImageCreationResults(props: ImageCreationResultsProps) {
  const { t, i18n } = useTranslation()
  const skipRef = useRef<(() => void) | null>(null)
  const captionRef = useRef<HTMLHeadingElement>(null)
  const skipButtonRef = useRef<HTMLButtonElement>(null)
  const prefersReduced = useMediaQuery('(prefers-reduced-motion: reduce)')
  const [manualReduced, setManualReduced] = useState(false)
  const reduced = Boolean(prefersReduced || manualReduced)
  const userId = useAuthStore((state) => state.auth.user?.id ?? 0)
  const currency = useSystemConfigStore((state) => state.config.currency)
  const quotaPerUnit =
    currency.quotaPerUnit > 0
      ? currency.quotaPerUnit
      : DEFAULT_CURRENCY_CONFIG.quotaPerUnit
  const locale = toIntlLocale(i18n.language)
  const generation = props.generation
  const [lightboxAsset, setLightboxAsset] = useState<number>()
  const [previewAttempt, setPreviewAttempt] = useState(0)
  const [detailAttempt, setDetailAttempt] = useState(0)
  const [developingKey, setDevelopingKey] = useState<string>()
  const [failedKey, setFailedKey] = useState<string>()
  const [observedPendingId, setObservedPendingId] = useState<number>()
  if (
    generation?.status === 'submitting' &&
    generation.id !== observedPendingId
  ) {
    setObservedPendingId(generation.id)
  } else if (
    observedPendingId !== undefined &&
    generation?.id !== observedPendingId
  ) {
    setObservedPendingId(undefined)
  }
  const [presentedImage, setPresentedImage] = useState<{
    userId: number
    generationId: number
    assetId: number
    width?: number
    height?: number
    source: string
    path: string | undefined
  }>()
  const [revealedScope, setRevealedScope] = useState({
    userId,
    assets: new Set<number>(),
  })
  if (revealedScope.userId !== userId) {
    setRevealedScope({ userId, assets: new Set<number>() })
    setObservedPendingId(undefined)
    setLightboxAsset(undefined)
    setPresentedImage(undefined)
  }
  const mediaPaths = useMemo(
    () =>
      [
        ...props.history,
        ...[generation, props.previousGeneration].filter(
          (item): item is ImageGeneration => !!item
        ),
      ].flatMap((item) =>
        item.assets.flatMap((asset) => [
          asset.content_url,
          asset.thumbnail_url,
          asset.download_url,
        ])
      ),
    [generation, props.history, props.previousGeneration]
  )
  const mediaQuery = useStudioMediaUrls(mediaPaths)
  const [mediaSnapshot, setMediaSnapshot] = useState({
    userId,
    source: mediaQuery.data?.urls,
    urls: mediaQuery.data?.urls ?? {},
    identityDenied: mediaQuery.identityDenied,
    deniedPaths: mediaQuery.data?.deniedPaths,
  })
  if (
    mediaSnapshot.userId !== userId ||
    mediaSnapshot.source !== mediaQuery.data?.urls ||
    mediaSnapshot.identityDenied !== mediaQuery.identityDenied ||
    mediaSnapshot.deniedPaths !== mediaQuery.data?.deniedPaths
  ) {
    setMediaSnapshot({
      userId,
      source: mediaQuery.data?.urls,
      identityDenied: mediaQuery.identityDenied,
      deniedPaths: mediaQuery.data?.deniedPaths,
      urls: mediaQuery.identityDenied
        ? {}
        : (mediaQuery.data?.urls ??
          (mediaSnapshot.userId === userId ? mediaSnapshot.urls : {})),
    })
  }
  const urls =
    !mediaQuery.identityDenied && mediaSnapshot.userId === userId
      ? mediaSnapshot.urls
      : undefined
  const deniedPaths = mediaQuery.data?.deniedPaths
  const presentedDenied =
    mediaQuery.identityDenied ||
    (presentedImage?.path && deniedPaths?.[presentedImage.path])
  if (presentedImage && presentedDenied) setPresentedImage(undefined)
  const assets =
    generation?.assets
      .filter((asset) => asset.state === 'ready')
      .sort(
        (left, right) => left.position - right.position || left.id - right.id
      ) ?? []
  const selectedAsset =
    assets.find((asset) => asset.id === props.selectedAssetId) ?? assets[0]
  const activeSubmission = !!props.activity && props.activity.phase !== 'idle'
  const previousGeneration =
    activeSubmission && selectedAsset ? generation : props.previousGeneration
  const previousAssets = previousGeneration?.assets
    .filter((asset) => asset.state === 'ready')
    .sort((left, right) => left.position - right.position || left.id - right.id)
  const previousAsset =
    activeSubmission && selectedAsset
      ? selectedAsset
      : (previousAssets?.find((asset) => asset.id === props.previousAssetId) ??
        previousAssets?.[0])
  const previousSource = signedStudioMediaUrl(
    previousAsset?.content_url,
    urls,
    deniedPaths,
    mediaQuery.identityDenied
  )
  const previousThumbnail = signedStudioMediaUrl(
    previousAsset?.thumbnail_url,
    urls,
    deniedPaths,
    mediaQuery.identityDenied
  )
  const source = signedStudioMediaUrl(
    selectedAsset?.content_url,
    urls,
    deniedPaths,
    mediaQuery.identityDenied
  )
  const download = signedStudioMediaUrl(
    selectedAsset?.download_url || selectedAsset?.content_url,
    urls,
    deniedPaths,
    mediaQuery.identityDenied
  )
  const checkingOutcome =
    !!generation && isImageGenerationCheckingOutcome(generation)
  const unknown = generation?.status === 'unknown'
  const hasFailure =
    generation?.status === 'failed' || generation?.status === 'archive_failed'
  const pending = activeSubmission || generation?.status === 'submitting'
  const eligible =
    !!generation &&
    (observedPendingId === generation.id ||
      props.submittedGenerationId === generation.id)
  const showImage = !!(
    generation &&
    selectedAsset &&
    source &&
    !pending &&
    !hasFailure &&
    !unknown
  )
  const loadKey = JSON.stringify([
    userId,
    generation?.id,
    selectedAsset?.id,
    source,
    previewAttempt,
  ])
  const decoded =
    showImage &&
    presentedImage?.userId === userId &&
    presentedImage.assetId === selectedAsset?.id &&
    presentedImage.source === source &&
    presentedImage.generationId === generation?.id
  const developing = showImage && !reduced && developingKey === loadKey
  const holdingPrevious = !!(
    showImage &&
    presentedImage &&
    !presentedDenied &&
    presentedImage.userId === userId &&
    presentedImage.generationId === generation?.id &&
    presentedImage.assetId !== selectedAsset?.id &&
    failedKey !== loadKey
  )
  const errorKey = generation ? getImageGenerationErrorKey(generation) : null
  const canRegenerate =
    !!generation &&
    ['succeeded', 'partial', 'failed'].includes(generation.status) &&
    !pending
  const currentNumber = props.history.findIndex(
    (item) => item.id === generation?.id
  )
  const detailPrevious =
    lightboxAsset !== undefined &&
    lightboxAsset === previousAsset?.id &&
    !!previousSource
  const detailAsset = detailPrevious ? previousAsset : selectedAsset
  const detailGeneration = detailPrevious ? previousGeneration : generation
  const detailSource = detailPrevious ? previousSource : source
  const lightboxOpen =
    !!detailAsset &&
    !!detailSource &&
    lightboxAsset === detailAsset.id &&
    (detailPrevious || showImage)
  if (lightboxAsset !== undefined && !lightboxOpen) setLightboxAsset(undefined)

  let state:
    | 'submitting'
    | 'generating'
    | 'developing'
    | 'success'
    | 'error'
    | 'checking'
    | 'preview-error'
    | 'preparing'
    | 'empty' = 'empty'
  let title = t('Your next creation starts here')
  let description = t(
    'Describe an idea. Your results will appear here, ready for the next step.'
  )
  if (activeSubmission) {
    state = 'submitting'
    description = ''
    switch (props.activity?.phase) {
      case 'preparing':
        title = t('Preparing reference images')
        break
      case 'validating':
        title = t('Validating generation settings')
        break
      case 'uploading': {
        title = t('Uploading reference images')
        const progress = props.activity.progress
        if (typeof progress === 'number' && Number.isFinite(progress)) {
          title += ` · ${Math.round(Math.max(0, Math.min(100, progress)))}%`
        }
        break
      }
      default:
        title = t('Submitting generation')
        description = t('Your image request is being processed')
    }
  } else if (checkingOutcome || unknown) {
    state = 'checking'
    title = checkingOutcome
      ? t('imageStudio.status.confirming')
      : t('imageStudio.status.unknown')
    description = ''
  } else if (pending) {
    state = 'generating'
    title = t('Creating your next image')
    description = t('Waiting for the model. Your previous results are saved.')
  } else if (hasFailure || (generation && !selectedAsset)) {
    state = 'error'
    title = t('No available result from this creation')
    description = ''
  } else if (selectedAsset) {
    description = ''
    if ((!source && !mediaQuery.isPending) || failedKey === loadKey) {
      state = 'preview-error'
      title = t('Preview unavailable')
    } else if (developing) {
      state = 'developing'
      title = t('Developing image')
    } else if (decoded) {
      state = 'success'
      title = t('Image ready')
    } else {
      state = 'preparing'
      title = t('Preparing preview')
    }
  }

  let field: ImageLightFieldState | undefined
  if (state === 'developing') field = 'developing'
  else if (state === 'preparing' && eligible) field = 'generating'
  else if (state !== 'empty' && state !== 'preparing' && state !== 'success') {
    field = state
  }
  let step = 2
  if (state === 'submitting') step = 0
  else if (['checking', 'generating', 'error'].includes(state)) step = 1
  const renderNotice =
    generation &&
    !activeSubmission &&
    (checkingOutcome || unknown || hasFailure)
  const previousEntry = previousAsset &&
    previousSource &&
    previousGeneration && (
      <button
        className='image-darkroom-previous'
        type='button'
        aria-haspopup='dialog'
        onClick={() => setLightboxAsset(previousAsset.id)}
      >
        <img
          alt={previousGeneration.prompt}
          src={previousThumbnail || previousSource}
          loading='lazy'
          decoding='async'
        />
        <span>
          <small>{t('Previous result')}</small>
          <strong>{previousGeneration.prompt}</strong>
        </span>
        <Maximize2 aria-hidden='true' />
      </button>
    )
  const width = (decoded && presentedImage?.width) || selectedAsset?.width
  const height = (decoded && presentedImage?.height) || selectedAsset?.height
  let aspect = 16 / 9
  if (width && height && !activeSubmission) aspect = width / height
  else if (generation && !activeSubmission) {
    const requested = String(
      generation.parameters?.size ?? generation.parameters?.aspect_ratio ?? ''
    ).match(/^(\d+)\s*[:x×]\s*(\d+)$/i)
    if (requested && Number(requested[1]) > 0 && Number(requested[2]) > 0) {
      aspect = Number(requested[1]) / Number(requested[2])
    }
  }

  return (
    <section
      className='image-create-results'
      aria-label={t('Current creation results')}
    >
      <div className='image-create-result-heading'>
        <div>
          <span
            className={cn(
              'image-create-status-dot',
              (pending || checkingOutcome) && 'is-pending',
              !activeSubmission && hasFailure && 'is-error'
            )}
            aria-hidden='true'
          />
          <strong title={!activeSubmission ? generation?.prompt : undefined}>
            {(!activeSubmission && generation?.prompt) ||
              t('Current creation results')}
          </strong>
          {!activeSubmission && currentNumber >= 0 && (
            <span className='image-create-version'>
              #{props.history.length - currentNumber}
            </span>
          )}
        </div>
        <button
          type='button'
          className='image-darkroom-reduce'
          role='switch'
          aria-checked={reduced}
          disabled={!!prefersReduced}
          onClick={() => setManualReduced(!manualReduced)}
        >
          <span aria-hidden='true' />
          {t('Reduce motion')}
        </button>
      </div>
      <div className='image-darkroom' data-state={state}>
        <div className='image-darkroom-easel'>
          <div
            className='image-create-stage image-darkroom-frame'
            style={{ '--image-paper-aspect': aspect } as CSSProperties}
          >
            {field && <ImageLightField state={field} reduced={reduced} />}
            {state === 'empty' && (
              <ImageIcon
                className='image-darkroom-empty-icon'
                aria-hidden='true'
              />
            )}
            {holdingPrevious && presentedImage && (
              <>
                <img
                  className='image-create-transition-image'
                  src={presentedImage.source}
                  alt=''
                  aria-hidden='true'
                />
                <span className='image-create-previous-label'>
                  {t('Previous result')}
                </span>
              </>
            )}
            {showImage && generation && selectedAsset && source && (
              <CreationImage
                key={loadKey}
                asset={selectedAsset}
                source={source}
                prompt={generation.prompt}
                revealed={revealedScope.assets}
                reduced={reduced}
                eligible={eligible}
                skipRef={skipRef}
                onDevelopingChange={(active) => {
                  if (
                    !active &&
                    document.activeElement === skipButtonRef.current
                  ) {
                    captionRef.current?.focus({ preventScroll: true })
                  }
                  if (active) {
                    setDevelopingKey(loadKey)
                  } else {
                    setDevelopingKey((current) =>
                      current === loadKey ? undefined : current
                    )
                  }
                }}
                onPreviewError={() => setFailedKey(loadKey)}
                onOpen={() => setLightboxAsset(selectedAsset.id)}
                onRetry={() => {
                  setPreviewAttempt((value) => value + 1)
                  void mediaQuery.refetch()
                }}
                onDecoded={(decodedSource, width, height, firstExposure) => {
                  if (firstExposure) setDevelopingKey(loadKey)
                  setFailedKey((current) =>
                    current === loadKey ? undefined : current
                  )
                  setPresentedImage({
                    userId,
                    generationId: generation.id,
                    width,
                    height,
                    assetId: selectedAsset.id,
                    source: decodedSource,
                    path: selectedAsset.content_url,
                  })
                }}
              />
            )}
          </div>
        </div>
        <div className='image-darkroom-caption'>
          <div className='image-darkroom-copy'>
            <h3
              ref={captionRef}
              tabIndex={-1}
              aria-live='polite'
              aria-atomic='true'
            >
              {title}
            </h3>
            {description && <p>{description}</p>}
            {renderNotice && (
              <div className='image-darkroom-notice'>
                <ImageGenerationNotice generation={generation} showSupport />
              </div>
            )}
            {generation && !activeSubmission && (
              <small className='image-darkroom-count'>
                {t('imageStudio.outputCount', {
                  ready: generation.succeeded_count,
                  total: generation.requested_count,
                })}
              </small>
            )}
          </div>
          {(state === 'submitting' || state === 'generating') && (
            <GenerationClock
              key={activeSubmission ? 'submission' : generation?.id}
              startedAt={
                activeSubmission
                  ? undefined
                  : generation?.started_at || generation?.created_at
              }
            />
          )}
          {developing && (
            <Button
              ref={skipButtonRef}
              type='button'
              variant='outline'
              className='image-create-button'
              onClick={() => {
                skipRef.current?.()
                captionRef.current?.focus({ preventScroll: true })
              }}
            >
              {t('View original now')}
            </Button>
          )}
          {state === 'preview-error' && (
            <Button
              type='button'
              variant='outline'
              className='image-create-button'
              onClick={() => {
                setPreviewAttempt((value) => value + 1)
                void mediaQuery.refetch()
              }}
            >
              <RotateCw aria-hidden='true' />
              {t('Retry')}
            </Button>
          )}
          {state === 'empty' && props.onExploreSamples && (
            <Button
              variant='outline'
              className='image-create-button'
              onClick={props.onExploreSamples}
            >
              <Lightbulb aria-hidden='true' />
              {t('Find inspiration')}
            </Button>
          )}
        </div>
        {state !== 'empty' && (
          <ol className='image-darkroom-rail' aria-label={t('Creation stages')}>
            {[t('Submit'), t('imageStudio.mode.generation'), t('Develop')].map(
              (label, index) => (
                <li
                  key={label}
                  aria-current={index === step ? 'step' : undefined}
                  data-done={index < step}
                >
                  {label}
                </li>
              )
            )}
          </ol>
        )}
      </div>
      {previousEntry &&
        (props.previousHost
          ? createPortal(previousEntry, props.previousHost)
          : previousEntry)}
      {!activeSubmission && assets.length > 1 && (
        <div
          className='image-create-asset-strip'
          aria-label={t('Images in this batch: {{count}}', {
            count: assets.length,
          })}
        >
          {assets.map((asset, index) => {
            const thumbnail = signedStudioMediaUrl(
              asset.thumbnail_url || asset.content_url,
              urls,
              deniedPaths,
              mediaQuery.identityDenied
            )
            return (
              <button
                key={asset.id}
                type='button'
                aria-pressed={selectedAsset?.id === asset.id}
                aria-label={t('Select image {{number}}', { number: index + 1 })}
                onClick={() => props.onSelectAsset(asset.id)}
              >
                {thumbnail ? (
                  <img src={thumbnail} alt='' loading='lazy' decoding='async' />
                ) : (
                  <ImageIcon aria-hidden='true' />
                )}
                <span>
                  {index + 1} / {assets.length}
                </span>
              </button>
            )
          })}
        </div>
      )}
      {generation && !activeSubmission && (
        <div className='image-create-result-actions'>
          {selectedAsset && (
            <Button
              className='image-create-button'
              variant='outline'
              disabled={props.pendingEdit || pending || holdingPrevious}
              onClick={() => props.onEditAsset(selectedAsset, generation)}
            >
              <ImagePlus aria-hidden='true' />
              {t('Use this image to edit')}
            </Button>
          )}
          {canRegenerate && (
            <Button
              className='image-create-button image-create-quiet'
              variant='ghost'
              disabled={props.pendingEdit}
              onClick={() => props.onRegenerate(generation)}
            >
              <RotateCw aria-hidden='true' />
              {generation.status === 'failed'
                ? t('Retry generation')
                : t('Generate again')}
            </Button>
          )}
          {(generation.status === 'submitting' || unknown) && (
            <Button
              className='image-create-button image-create-quiet'
              variant='ghost'
              disabled={props.checkingStatus}
              onClick={() => props.onCheckStatus(generation)}
            >
              <RotateCw aria-hidden='true' />
              {t('Check status')}
            </Button>
          )}
          {download && (
            <a
              className='image-create-button image-create-quiet image-create-download'
              href={download}
              download
              aria-label={t('imageStudio.download')}
            >
              <Download aria-hidden='true' />
              <span className='sr-only'>{t('imageStudio.download')}</span>
            </a>
          )}
        </div>
      )}
      {generation?.status === 'partial' && !activeSubmission && errorKey && (
        <div className='image-create-task-feedback is-error'>
          <CircleAlert aria-hidden='true' />
          <span>{t(errorKey)}</span>
        </div>
      )}
      {props.history.length > 0 && (
        <>
          <div className='image-create-history-heading'>
            <span>{t('This creation session')}</span>
            <span>
              {t('Creations: {{count}}', { count: props.history.length })}
            </span>
          </div>
          <div
            className='image-create-history'
            aria-label={t('This creation session')}
          >
            {props.history.map((item, index) => {
              const cover = item.assets
                .filter((asset) => asset.state === 'ready')
                .sort(
                  (left, right) =>
                    left.position - right.position || left.id - right.id
                )[0]
              const thumbnail = signedStudioMediaUrl(
                cover?.thumbnail_url || cover?.content_url,
                urls,
                deniedPaths,
                mediaQuery.identityDenied
              )
              const historyStatus = isImageGenerationCheckingOutcome(item)
                ? t('imageStudio.status.confirming')
                : t(`imageStudio.status.${item.status}`)
              return (
                <button
                  key={item.id}
                  type='button'
                  className='image-create-history-item'
                  aria-pressed={generation?.id === item.id}
                  aria-label={t('View creation {{number}}: {{status}}', {
                    number: props.history.length - index,
                    status: historyStatus,
                  })}
                  onClick={() => props.onSelectGeneration(item.id)}
                >
                  {thumbnail ? (
                    <img
                      src={thumbnail}
                      alt=''
                      loading='lazy'
                      decoding='async'
                    />
                  ) : (
                    <span className='image-create-history-placeholder'>
                      <ImageIcon aria-hidden='true' />
                    </span>
                  )}
                  <span>
                    <span>#{props.history.length - index}</span>
                    <span>{historyStatus}</span>
                  </span>
                </button>
              )
            })}
          </div>
        </>
      )}
      {generation && (
        <details className='image-create-task-details'>
          <summary>
            {t('Creation details')}
            <ChevronDown aria-hidden='true' />
          </summary>
          <dl>
            <div>
              <dt>{t('Model')}</dt>
              <dd>{generation.model}</dd>
            </div>
            <div>
              <dt>{t('Requested images')}</dt>
              <dd>{generation.requested_count}</dd>
            </div>
            <div>
              <dt>{t('Quota used')}</dt>
              <dd>
                {formatBillingCurrencyFromUSD(
                  generation.final_quota / quotaPerUnit,
                  { digitsLarge: 2, digitsSmall: 4, abbreviate: false }
                )}
              </dd>
            </div>
            <div>
              <dt>{t('Created at')}</dt>
              <dd>
                {new Date(generation.created_at * 1000).toLocaleString(locale)}
              </dd>
            </div>
            {generation.request_id && (
              <div>
                <dt>{t('Request ID')}</dt>
                <dd>
                  <ImageRequestId value={generation.request_id} />
                </dd>
              </div>
            )}
            {Object.entries(generation.parameters).map(([key, value]) => (
              <div key={key}>
                <dt>{key}</dt>
                <dd>{String(value)}</dd>
              </div>
            ))}
          </dl>
          <p className='image-create-task-prompt'>{generation.prompt}</p>
        </details>
      )}
      <Dialog
        open={lightboxOpen}
        onOpenChange={(open) => {
          if (!open) setLightboxAsset(undefined)
        }}
      >
        <DialogContent className='image-create-lightbox'>
          <DialogHeader>
            <DialogTitle>{t('Image details')}</DialogTitle>
            <DialogDescription>{detailGeneration?.prompt}</DialogDescription>
          </DialogHeader>
          {detailSource && detailGeneration && detailAsset && (
            <div className='image-creation-workbench image-create-detail-preview'>
              <div className='image-create-stage'>
                <CreationImage
                  key={`${userId}:${detailAsset.id}:${detailSource}:${detailAttempt}:details`}
                  asset={detailAsset}
                  source={detailSource}
                  prompt={detailGeneration.prompt}
                  reduced
                  eligible={false}
                  revealed={revealedScope.assets}
                  onRetry={() => {
                    setDetailAttempt((value) => value + 1)
                    void mediaQuery.refetch()
                  }}
                />
              </div>
            </div>
          )}
        </DialogContent>
      </Dialog>
    </section>
  )
}

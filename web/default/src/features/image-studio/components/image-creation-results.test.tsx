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
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, test, vi } from 'vitest'

import { useSystemConfigStore } from '@/stores/system-config-store'

import type { ImageAsset, ImageGeneration } from '../types'
import {
  ImageCreationResults,
  type ImageCreationResultsProps,
} from './image-creation-results'

const media = vi.hoisted(() => ({
  urls: {} as Record<string, string>,
  deniedPaths: {} as Record<string, 403 | 404>,
  identityDenied: false,
  pending: false,
  reduced: false,
  refetch: vi.fn(),
}))
vi.mock('@/lib/studio-media', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/studio-media')>()),
  useStudioMediaUrls: () => ({
    data: { urls: media.urls, deniedPaths: media.deniedPaths },
    identityDenied: media.identityDenied,
    isPending: media.pending,
    refetch: media.refetch,
  }),
}))
vi.mock('@/hooks/use-media-query', () => ({
  useMediaQuery: () => media.reduced,
}))

const asset = (id: number): ImageAsset => ({
  id,
  position: id,
  state: 'ready',
  thumbnail_state: 'ready',
  mime_type: 'image/png',
  size_bytes: 128,
  width: 768,
  height: 1024,
  content_url: `/content-${id}.png`,
  thumbnail_url: `/thumbnail-${id}.png`,
  download_url: `/download-${id}.png`,
})
const generation = (
  overrides: Partial<ImageGeneration> = {}
): ImageGeneration => ({
  id: 1,
  model_profile_id: 7,
  specification_version: 2,
  model: 'gpt-image-2',
  prompt: 'A ceramic camellia',
  parameters: { size: '768x1024', quality: 'high' },
  request_id: 'request-1',
  status: 'succeeded',
  requested_count: 2,
  succeeded_count: 2,
  final_quota: 20_000,
  started_at: 1,
  finished_at: 2,
  created_at: 1,
  assets: [asset(2), asset(1)],
  ...overrides,
})
const propsFor = (
  item = generation()
): ImageCreationResultsProps & { generation: ImageGeneration } => ({
  generation: item,
  history: [item],
  onSelectGeneration: vi.fn(),
  onSelectAsset: vi.fn(),
  onRegenerate: vi.fn(),
  onEditAsset: vi.fn(),
  onCheckStatus: vi.fn(),
})
// jsdom does not start CSS animations. Own this image's finish event so a
// test can deliver it after skip, revocation or a change of task.
function simulateExposure(image: HTMLElement) {
  let complete!: () => void
  const finished = new Promise<void>((resolve) => {
    complete = resolve
  })
  Object.defineProperty(image, 'getAnimations', {
    value: () => [{ animationName: 'image-darkroom-color-print', finished }],
  })
  return complete
}
beforeEach(() => {
  media.urls = {}
  media.pending = false
  media.deniedPaths = {}
  media.identityDenied = false
  media.reduced = false
})

describe('creation workbench results', () => {
  test('preserves asset order and binds selection, editing, retry and download to the real task', async () => {
    const props = propsFor()
    render(<ImageCreationResults {...props} />)
    const image = screen.getByRole('img', { name: props.generation.prompt })
    expect(image).toHaveAttribute('src', '/content-1.png')
    expect(image).toHaveAttribute('width', '768')
    expect(image).toHaveAttribute('height', '1024')
    await userEvent.click(
      screen.getByRole('button', { name: 'Select image 2' })
    )
    expect(props.onSelectAsset).toHaveBeenCalledExactlyOnceWith(2)
    await userEvent.click(
      screen.getByRole('button', { name: 'Use this image to edit' })
    )
    expect(props.onEditAsset).toHaveBeenCalledExactlyOnceWith(
      props.generation.assets[1],
      props.generation
    )
    await userEvent.click(
      screen.getByRole('button', { name: 'Generate again' })
    )
    expect(props.onRegenerate).toHaveBeenCalledExactlyOnceWith(props.generation)
    expect(
      screen.getByRole('link', { name: 'imageStudio.download' })
    ).toHaveAttribute('href', '/download-1.png')
  })

  test('revoked media is removed from the current result and the held transition image', async () => {
    const first = asset(1)
    first.content_url = '/api/image-studio/assets/1/content'
    const second = asset(2)
    second.content_url = '/api/image-studio/assets/2/content'
    media.urls = {
      [first.content_url]: 'https://media.test/first',
      [second.content_url]: 'https://media.test/second',
    }
    const props = propsFor(generation({ assets: [first, second] }))
    const view = render(<ImageCreationResults {...props} selectedAssetId={1} />)
    const image = screen.getByRole('img', { name: props.generation.prompt })
    Object.defineProperty(image, 'decode', {
      value: vi.fn().mockResolvedValue(undefined),
    })
    fireEvent.load(image)
    await waitFor(() => expect(image).toBeVisible())
    view.rerender(<ImageCreationResults {...props} selectedAssetId={2} />)
    expect(
      view.container.querySelector('.image-create-transition-image')
    ).toHaveAttribute('src', 'https://media.test/first')
    media.deniedPaths = { [first.content_url]: 403 }
    view.rerender(<ImageCreationResults {...props} selectedAssetId={2} />)
    expect(
      view.container.querySelector('.image-create-transition-image')
    ).toBeNull()
    media.deniedPaths = { [second.content_url]: 404 }
    view.rerender(<ImageCreationResults {...props} selectedAssetId={2} />)
    expect(
      screen.queryByRole('img', { name: props.generation.prompt })
    ).not.toBeInTheDocument()
  })

  test.each([
    '/api/image-studio/assets/1/content',
    'https://legacy.test/image',
  ])('identity rejection removes cached media %s', (path) => {
    const item = asset(1)
    item.content_url = path
    media.urls = { [item.content_url]: 'https://media.test/first' }
    const props = propsFor(generation({ assets: [item] }))
    const view = render(<ImageCreationResults {...props} />)
    expect(
      screen.getByRole('img', { name: props.generation.prompt })
    ).toHaveAttribute(
      'src',
      path.startsWith('/api/') ? 'https://media.test/first' : path
    )
    media.identityDenied = true
    view.rerender(<ImageCreationResults {...props} />)
    expect(
      screen.queryByRole('img', { name: props.generation.prompt })
    ).not.toBeInTheDocument()
  })

  test('develops a newly submitted result after decode and lets the keyboard reveal the original', async () => {
    const props = { ...propsFor(), submittedGenerationId: 1 }
    const view = render(<ImageCreationResults {...props} />)
    const image = screen.getByRole('img', { name: props.generation.prompt })
    simulateExposure(image)
    const skip = { name: 'View original now' }
    let finish!: () => void
    Object.defineProperty(image, 'decode', {
      value: () =>
        new Promise<void>((resolve) => {
          finish = resolve
        }),
    })
    fireEvent.load(image)
    expect(image).not.toBeVisible()
    expect(screen.queryByRole('button', skip)).not.toBeInTheDocument()
    await act(async () => finish())
    const button = await screen.findByRole('button', skip)
    button.focus()
    await userEvent.keyboard('{Enter}')
    expect(screen.queryByRole('button', skip)).not.toBeInTheDocument()
    expect(image).toBeVisible()

    const updated = {
      ...props.generation,
      assets: props.generation.assets.map((item) => ({
        ...item,
        content_url: `${item.content_url}?refresh=1`,
      })),
    }
    view.rerender(<ImageCreationResults {...props} generation={updated} />)
    const refreshed = screen.getByRole('img', { name: props.generation.prompt })
    await act(async () => {
      fireEvent.load(refreshed)
      if (refreshed === image) finish()
    })
    expect(refreshed).toBeVisible()
    expect(screen.queryByRole('button', skip)).not.toBeInTheDocument()
    view.rerender(<ImageCreationResults {...props} selectedAssetId={2} />)
    view.rerender(<ImageCreationResults {...props} selectedAssetId={1} />)
    const revisited = screen.getByRole('img', { name: props.generation.prompt })
    fireEvent.load(revisited)
    await waitFor(() => expect(revisited).toBeVisible())
    expect(screen.queryByRole('button', skip)).not.toBeInTheDocument()
  })

  test('opens a historical result directly and never develops it after revisiting', async () => {
    const props = propsFor()
    const view = render(<ImageCreationResults {...props} />)
    for (const id of [1, 2, 1]) {
      view.rerender(<ImageCreationResults {...props} selectedAssetId={id} />)
      const image = screen.getByRole('img', { name: props.generation.prompt })
      fireEvent.load(image)
      await waitFor(() => expect(image).toBeVisible())
      expect(
        screen.queryByRole('button', { name: 'View original now' })
      ).not.toBeInTheDocument()
    }
  })

  test('withdrawing media during development removes every exposure of the source and ignores its old completion', async () => {
    const item = asset(1)
    item.content_url = '/api/image-studio/assets/1/content'
    const signed = 'https://media.test/exposure'
    media.urls = { [item.content_url]: signed }
    const props = {
      ...propsFor(generation({ assets: [item] })),
      submittedGenerationId: 1,
    }
    const view = render(<ImageCreationResults {...props} />)
    const image = screen.getByRole('img', { name: props.generation.prompt })
    const finish = simulateExposure(image)
    fireEvent.load(image)
    await screen.findByRole('button', { name: 'View original now' })
    media.deniedPaths = { [item.content_url]: 403 }
    view.rerender(<ImageCreationResults {...props} />)
    await act(async () => finish())
    expect(view.container.querySelector(`img[src="${signed}"]`)).toBeNull()
    expect(
      screen.queryByRole('button', { name: 'View original now' })
    ).not.toBeInTheDocument()
    expect(screen.getByText('Preview unavailable')).toBeVisible()
  })

  test('switching on reduced motion finishes the current exposure and keeps its original visible', async () => {
    const props = { ...propsFor(), submittedGenerationId: 1 }
    render(<ImageCreationResults {...props} />)
    const image = screen.getByRole('img', { name: props.generation.prompt })
    const finish = simulateExposure(image)
    fireEvent.load(image)
    await screen.findByRole('button', { name: 'View original now' })
    const control = screen.getByRole('switch', { name: 'Reduce motion' })
    await userEvent.click(control)
    expect(control).toBeChecked()
    expect(
      screen.queryByRole('button', { name: 'View original now' })
    ).not.toBeInTheDocument()
    await userEvent.click(control)
    await act(async () => finish())
    expect(image).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'View original now' })
    ).not.toBeInTheDocument()
  })

  test('honors a preference change while the result is still decoding', async () => {
    const props = { ...propsFor(), submittedGenerationId: 1 }
    render(<ImageCreationResults {...props} />)
    const image = screen.getByRole('img', { name: props.generation.prompt })
    let decoded!: () => void
    const pending = new Promise<void>((resolve) => {
      decoded = resolve
    })
    Object.defineProperty(image, 'decode', { value: () => pending })
    simulateExposure(image)
    fireEvent.load(image)
    const control = screen.getByRole('switch', { name: 'Reduce motion' })
    await userEvent.click(control)
    await act(async () => decoded())
    await userEvent.click(control)
    expect(screen.getByText('Image ready')).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'View original now' })
    ).toBeNull()
  })

  test('uses decoded image dimensions and resets actual-size viewing when selecting another image', async () => {
    const user = userEvent.setup()
    const props = propsFor()
    const view = render(<ImageCreationResults {...props} />)
    const image = screen.getByRole('img', { name: props.generation.prompt })
    const fit = screen.getByRole('button', { name: 'Fit image' })
    const actual = screen.getByRole('button', { name: 'Actual size' })
    expect(fit).toHaveAttribute('aria-pressed', 'true')
    expect(actual).toHaveAttribute('aria-pressed', 'false')
    expect(fit).toBeDisabled()
    expect(actual).toBeDisabled()
    Object.defineProperties(image, {
      naturalWidth: { value: 1600 },
      naturalHeight: { value: 900 },
    })
    fireEvent.load(image)
    await waitFor(() => expect(actual).toBeEnabled())
    expect(fit).toBeEnabled()
    expect(screen.getByText('1600 × 900')).toBeVisible()
    expect(image).toHaveAttribute('width', '1600')
    expect(image).toHaveAttribute('height', '900')
    expect(image.closest('[data-view]')).toHaveAttribute('data-view', 'fit')

    await user.click(actual)
    expect(actual).toHaveAttribute('aria-pressed', 'true')
    expect(fit).toHaveAttribute('aria-pressed', 'false')
    expect(image.closest('[data-view]')).toHaveAttribute('data-view', 'actual')
    await user.click(fit)
    expect(fit).toHaveAttribute('aria-pressed', 'true')
    expect(actual).toHaveAttribute('aria-pressed', 'false')
    expect(image.closest('[data-view]')).toHaveAttribute('data-view', 'fit')

    await user.click(actual)
    view.rerender(<ImageCreationResults {...props} selectedAssetId={2} />)
    const nextImage = screen.getByRole('img', {
      name: props.generation.prompt,
    })
    const nextFit = screen.getByRole('button', { name: 'Fit image' })
    const nextActual = screen.getByRole('button', { name: 'Actual size' })
    expect(nextFit).toHaveAttribute('aria-pressed', 'true')
    expect(nextActual).toHaveAttribute('aria-pressed', 'false')
    expect(nextFit).toBeDisabled()
    expect(nextActual).toBeDisabled()
    expect(nextImage.closest('[data-view]')).toHaveAttribute('data-view', 'fit')
    Object.defineProperties(nextImage, {
      naturalWidth: { value: 900 },
      naturalHeight: { value: 1600 },
    })
    fireEvent.load(nextImage)
    await waitFor(() => expect(nextActual).toBeEnabled())
    expect(screen.getByText('900 × 1600')).toBeVisible()
    expect(nextFit).toHaveAttribute('aria-pressed', 'true')
  })

  test('ignores a stale decode when switching images', async () => {
    const props = propsFor()
    const view = render(<ImageCreationResults {...props} />)
    const first = screen.getByRole('img', { name: props.generation.prompt })
    let finishOld!: () => void
    Object.defineProperty(first, 'decode', {
      value: () =>
        new Promise<void>((resolve) => {
          finishOld = resolve
        }),
    })
    fireEvent.load(first)
    view.rerender(<ImageCreationResults {...props} selectedAssetId={2} />)
    const second = screen.getByRole('img', { name: props.generation.prompt })
    await act(async () => finishOld())
    expect(second).not.toBeVisible()
    fireEvent.load(second)
    await waitFor(() => expect(second).toBeVisible())
    view.rerender(<ImageCreationResults {...props} selectedAssetId={1} />)
    const revisited = screen.getByRole('img', {
      name: props.generation.prompt,
    })
    fireEvent.load(revisited)
    await waitFor(() => expect(revisited).toBeVisible())
    expect(
      screen.queryByRole('button', { name: 'View original now' })
    ).not.toBeInTheDocument()
  })

  test.each(['submitting', 'unknown', 'archive_failed'] as const)(
    'does not offer a billable retry for %s',
    async (status) => {
      const item = generation({
        status,
        assets: [],
        succeeded_count: 0,
        error_message: 'Private upstream balance https://provider.example',
      })
      const props = propsFor(item)
      render(<ImageCreationResults {...props} />)
      expect(
        screen.queryByRole('button', { name: 'Generate again' })
      ).not.toBeInTheDocument()
      expect(
        screen.queryByRole('button', { name: 'Retry generation' })
      ).not.toBeInTheDocument()
      expect(
        screen.queryByText(/Private upstream|provider\.example/)
      ).not.toBeInTheDocument()
      if (status !== 'archive_failed') {
        await userEvent.click(
          screen.getByRole('button', { name: 'Check status' })
        )
        expect(props.onCheckStatus).toHaveBeenCalledExactlyOnceWith(item)
      }
    }
  )

  test('keeps a rate-limited task open past its estimated check and reports a refund only on confirmation', () => {
    const item = generation({
      status: 'submitting',
      execution_state: 'unknown',
      error_code: 'image_rate_limited',
      recovery_deadline_at: 12345,
      assets: [],
      succeeded_count: 0,
      final_quota: 0,
    })
    const { rerender } = render(<ImageCreationResults {...propsFor(item)} />)
    expect(
      screen.getByText('The image service rate-limited this request.')
    ).toBeVisible()
    expect(screen.getByText(/Result check deadline/)).toBeVisible()
    expect(
      screen.queryByText('Your reserved quota has been refunded.')
    ).not.toBeInTheDocument()
    rerender(
      <ImageCreationResults
        {...propsFor({
          ...item,
          status: 'unknown',
          billing_outcome: 'refunded',
        })}
      />
    )
    expect(
      screen.getByText('The image service rate-limited this request.')
    ).toBeVisible()
    expect(
      screen.getByText('Your reserved quota has been refunded.')
    ).toBeVisible()
    expect(screen.queryByText(/Result check deadline/)).not.toBeInTheDocument()
  })

  test.each([
    ['queued', 'Queued'],
    ['preparing', 'Preparing image request'],
    ['dispatching', 'Waiting for image result'],
    ['result_ready', 'Preparing image result'],
    [undefined, 'Creating your next image'],
    ['unrecognized', 'Creating your next image'],
  ])(
    'describes the %s execution state while the task is pending',
    (executionState, title) => {
      const item = generation({
        status: 'submitting',
        execution_state: executionState,
        assets: [],
        succeeded_count: 0,
      })
      render(<ImageCreationResults {...propsFor(item)} />)

      expect(screen.getByRole('heading', { name: title })).toBeVisible()
    }
  )

  test('shows an uncertain dispatch as checking and never offers a retry', async () => {
    const item = generation({
      status: 'submitting',
      execution_state: 'unknown',
      assets: [],
      succeeded_count: 0,
    })
    const props = propsFor(item)
    render(<ImageCreationResults {...props} />)

    expect(screen.getAllByText('imageStudio.status.confirming')).toHaveLength(2)
    expect(
      screen.queryByText('imageStudio.status.submitting')
    ).not.toBeInTheDocument()
    expect(
      screen.getByText(
        'We are checking whether any images were saved. Wait before generating again and check this task in your library.'
      )
    ).toBeVisible()
    expect(
      screen.queryByText('Creating your next image')
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Generate again' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Retry generation' })
    ).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Check status' }))
    expect(props.onCheckStatus).toHaveBeenCalledExactlyOnceWith(item)
  })

  test('retains the previous decoded image while the selected image loads', async () => {
    const props = propsFor()
    const view = render(<ImageCreationResults {...props} />)
    fireEvent.load(screen.getByRole('img', { name: props.generation.prompt }))
    await waitFor(() =>
      expect(
        screen.getByRole('img', { name: props.generation.prompt })
      ).toBeVisible()
    )
    view.rerender(<ImageCreationResults {...props} selectedAssetId={2} />)
    expect(screen.getByText('Previous result')).toBeVisible()
    expect(
      view.container.querySelector('img[aria-hidden="true"]')
    ).toHaveAttribute('src', '/content-1.png')
    expect(
      screen.getByRole('button', { name: 'Use this image to edit' })
    ).toBeDisabled()
    const selected = screen.getByRole('img', { name: props.generation.prompt })
    expect(selected).not.toBeVisible()
    fireEvent.load(selected)
    await waitFor(() => expect(selected).toBeVisible())
    expect(screen.queryByText('Previous result')).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Use this image to edit' })
    ).toBeEnabled()
  })

  test('keeps the selected batch image open as the previous result through submission and delivery', async () => {
    const previous = generation()
    const active = generation({
      id: 2,
      status: 'submitting',
      assets: [],
      succeeded_count: 0,
      prompt: 'Next work',
    })
    const props = propsFor(previous)
    const view = render(
      <ImageCreationResults
        {...props}
        selectedAssetId={2}
        activity={{ phase: 'submitting' }}
      />
    )
    const previousButton = screen.getByRole('button', {
      name: /Previous result/,
    })
    expect(within(previousButton).getByRole('img')).toHaveAttribute(
      'src',
      '/thumbnail-2.png'
    )
    await userEvent.click(previousButton)
    const preview = screen.getByRole('dialog', { name: 'Image details' })
    const previousImage = within(preview).getByRole('img', {
      name: previous.prompt,
    })
    expect(previousImage).toHaveAttribute('src', '/content-2.png')

    const received = {
      ...props,
      previousGeneration: previous,
      previousAssetId: 2,
      generation: active,
      history: [active, previous],
    }
    view.rerender(<ImageCreationResults {...received} />)
    expect(previousImage).toBeInTheDocument()
    expect(previousImage).toHaveAttribute('src', '/content-2.png')
    view.rerender(
      <ImageCreationResults
        {...received}
        generation={{
          ...active,
          status: 'succeeded',
          assets: [asset(3)],
          succeeded_count: 1,
        }}
      />
    )
    expect(previousImage).toBeInTheDocument()
    expect(previousImage).toHaveAttribute('src', '/content-2.png')
  })

  test('distinguishes a retained previous image from the failed current task', async () => {
    const previous = generation()
    const current = generation({
      id: 2,
      status: 'failed',
      assets: [],
      succeeded_count: 0,
      prompt: 'Failed idea',
      error_code: 'image_service_unavailable',
    })
    const props = propsFor(current)
    render(
      <ImageCreationResults
        {...props}
        previousGeneration={previous}
        history={[current, previous]}
      />
    )
    expect(screen.getByText('Previous result')).toBeVisible()
    expect(
      screen.getByText('No available result from this creation')
    ).toBeVisible()
    const previousButton = screen.getByRole('button', {
      name: /Previous result/,
    })
    expect(within(previousButton).getByRole('img')).toHaveAttribute(
      'src',
      '/thumbnail-1.png'
    )
    await userEvent.click(previousButton)
    const preview = screen.getByRole('dialog', { name: 'Image details' })
    expect(
      within(preview).getByRole('img', { name: previous.prompt })
    ).toHaveAttribute('src', '/content-1.png')
    await userEvent.keyboard('{Escape}')
    expect(
      screen.queryByRole('button', { name: 'Use this image to edit' })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('link', { name: 'imageStudio.download' })
    ).not.toBeInTheDocument()
    await userEvent.click(
      screen.getByRole('button', { name: 'Retry generation' })
    )
    expect(props.onRegenerate).toHaveBeenCalledExactlyOnceWith(current)
    await userEvent.click(
      screen.getByRole('button', {
        name: 'View creation 1: imageStudio.status.succeeded',
      })
    )
    expect(props.onSelectGeneration).toHaveBeenCalledExactlyOnceWith(
      previous.id
    )
  })

  test('uses signed URLs without falling back to protected raw media', () => {
    const protectedAsset = {
      ...asset(1),
      content_url: '/api/image-studio/assets/1/content',
      thumbnail_url: '/api/image-studio/assets/1/thumbnail',
      download_url: '/api/image-studio/assets/1/download',
    }
    const props = propsFor(generation({ assets: [protectedAsset] }))
    const view = render(<ImageCreationResults {...props} />)
    expect(
      screen.queryByRole('img', { name: props.generation.prompt })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('link', { name: 'imageStudio.download' })
    ).not.toBeInTheDocument()
    media.urls = {
      [protectedAsset.content_url]: '/signed-content',
      [protectedAsset.download_url]: '/signed-download',
    }
    view.rerender(<ImageCreationResults {...props} />)
    expect(
      screen.getByRole('img', { name: props.generation.prompt })
    ).toHaveAttribute('src', '/signed-content')
    expect(
      screen.getByRole('link', { name: 'imageStudio.download' })
    ).toHaveAttribute('href', '/signed-download')
    media.urls = {}
    view.rerender(<ImageCreationResults {...props} />)
    expect(
      screen.queryByRole('img', { name: props.generation.prompt })
    ).not.toBeInTheDocument()
    expect(
      screen.queryByRole('link', { name: 'imageStudio.download' })
    ).not.toBeInTheDocument()
  })

  test('keeps the selected creation and site quota visible until an edit task is submitted', async () => {
    const currency = useSystemConfigStore.getState().config.currency
    useSystemConfigStore.getState().setConfig({
      currency: {
        ...currency,
        quotaDisplayType: 'USD',
        quotaPerUnit: 500_000,
        usdExchangeRate: 1,
      },
    })
    try {
      const props = propsFor()
      const view = render(
        <ImageCreationResults {...props} activity={{ phase: 'idle' }} />
      )
      fireEvent.load(screen.getByRole('img', { name: props.generation.prompt }))
      expect(
        screen.getByRole('button', { name: 'Generate again' })
      ).toBeVisible()
      await userEvent.click(screen.getByText('Creation details'))
      expect(screen.getByText('$0.04')).toBeVisible()
      view.rerender(
        <ImageCreationResults
          {...props}
          activity={{ phase: 'submitting', mode: 'edit' }}
        />
      )
      expect(screen.getByText('Submitting edit task')).toBeVisible()
      expect(
        screen.queryByRole('button', { name: 'Generate again' })
      ).not.toBeInTheDocument()
    } finally {
      useSystemConfigStore.getState().setConfig({ currency })
    }
  })

  test('respects reduced motion and opens the decoded image in a large view', async () => {
    const user = userEvent.setup()
    media.reduced = true
    const props = propsFor()
    render(<ImageCreationResults {...props} submittedGenerationId={1} />)
    const image = screen.getByRole('img', { name: props.generation.prompt })
    fireEvent.load(image)
    await waitFor(() => expect(image).toBeVisible())
    expect(
      screen.queryByRole('button', { name: 'View original now' })
    ).not.toBeInTheDocument()
    await user.click(
      screen.getAllByRole('button', { name: 'View image details' })[0]
    )
    const dialog = screen.getByRole('dialog', { name: 'Image details' })
    expect(dialog).toBeVisible()
    const largeImage = within(dialog).getByRole('img', {
      name: props.generation.prompt,
    })
    Object.defineProperties(largeImage, {
      naturalWidth: { value: 900 },
      naturalHeight: { value: 1600 },
    })
    fireEvent.load(largeImage)
    const fit = within(dialog).getByRole('button', { name: 'Fit image' })
    const actual = within(dialog).getByRole('button', { name: 'Actual size' })
    await waitFor(() => expect(actual).toBeEnabled())
    expect(fit).toHaveAttribute('aria-pressed', 'true')
    expect(actual).toHaveAttribute('aria-pressed', 'false')
    expect(within(dialog).getByText('900 × 1600')).toBeVisible()
    await user.click(actual)
    expect(actual).toHaveAttribute('aria-pressed', 'true')
    expect(fit).toHaveAttribute('aria-pressed', 'false')
    expect(largeImage.closest('[data-view]')).toHaveAttribute(
      'data-view',
      'actual'
    )
    await user.click(fit)
    expect(fit).toHaveAttribute('aria-pressed', 'true')
    expect(largeImage.closest('[data-view]')).toHaveAttribute(
      'data-view',
      'fit'
    )
  })
})

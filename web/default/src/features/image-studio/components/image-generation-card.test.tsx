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
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { describe, expect, test, vi } from 'vitest'

import ja from '@/i18n/locales/ja.json'
import zh from '@/i18n/locales/zh.json'
import { useSystemConfigStore } from '@/stores/system-config-store'

import type {
  ImageAsset,
  ImageGeneration,
  ImageGenerationStatus,
} from '../types'
import { ImageGenerationCard } from './image-generation-card'
import { ImageGenerationDetails } from './image-generation-details'

const asset = (position: number): ImageAsset => ({
  id: position + 10,
  position,
  state: 'ready',
  thumbnail_state: 'ready',
  mime_type: 'image/png',
  size_bytes: 128,
  width: 768,
  height: 1024,
  content_url: `/content-${String(position)}.png`,
  thumbnail_url: `/thumbnail-${String(position)}.png`,
  download_url: `/download-${String(position)}.png`,
})

const generation = (
  status: ImageGenerationStatus = 'succeeded'
): ImageGeneration => ({
  id: 1,
  model_profile_id: 7,
  specification_version: 2,
  model: 'gpt-image-2',
  prompt: 'A batch of images',
  parameters: { variants: 3 },
  request_id: 'request-1',
  status,
  requested_count: 3,
  succeeded_count: 3,
  final_quota: 20_000,
  started_at: 1,
  finished_at: 2,
  created_at: 1,
  assets: [asset(2), asset(0), asset(1)],
})

describe('image generation gallery actions', () => {
  test('uses a controlled error message instead of upstream account details or advertising', () => {
    const item = {
      ...generation('failed'),
      assets: [],
      error_code: 'image_service_unavailable',
      error_message:
        'Upstream balance exhausted. Buy credits at https://provider.example/advertisement',
    }
    render(
      <ImageGenerationCard
        generation={item}
        onDetails={vi.fn()}
        onRegenerate={vi.fn()}
      />
    )
    expect(
      screen.getByText(
        'Image generation is temporarily unavailable. Try another model or try again later.'
      )
    ).toBeVisible()
    expect(
      screen.queryByText(/Upstream balance|provider\.example/)
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Content safety warning')).not.toBeInTheDocument()
  })

  test('titles a confirmed content rejection and keeps the explicit retry action', async () => {
    const item = {
      ...generation('failed'),
      assets: [],
      error_code: 'upstream_content_policy',
    }
    const onRegenerate = vi.fn()
    render(
      <ImageGenerationCard
        generation={item}
        onDetails={vi.fn()}
        onRegenerate={onRegenerate}
      />
    )
    expect(screen.getByText('Content safety warning')).toBeVisible()
    expect(onRegenerate).not.toHaveBeenCalled()
    await userEvent.click(
      screen.getByRole('button', { name: 'Retry generation' })
    )
    expect(onRegenerate).toHaveBeenCalledExactlyOnceWith(item)
  })

  test('shows the first original-proportion cover and opens the entire batch in place', async () => {
    const onDetails = vi.fn()
    const item = generation()
    render(
      <ImageGenerationCard
        generation={item}
        onDetails={onDetails}
        onRegenerate={vi.fn()}
      />
    )

    const cover = screen.getByRole('img')
    expect(cover).toHaveAttribute('src', '/thumbnail-0.png')
    expect(cover).toHaveAttribute('width', '768')
    expect(cover).toHaveAttribute('height', '1024')
    expect(cover).not.toBeVisible()
    fireEvent.load(cover)
    await waitFor(() => expect(cover).toBeVisible())
    expect(screen.getByLabelText('Images in this batch: 3')).toBeVisible()
    await userEvent.click(
      screen.getByRole('button', { name: 'View image details' })
    )
    expect(onDetails).toHaveBeenCalledWith(item)
  })

  test.each([
    { status: 'succeeded', label: 'Generate again' },
    { status: 'partial', label: 'Generate again' },
    { status: 'failed', label: 'Retry generation' },
  ] as const)(
    'offers the correct explicit new-generation action for $status',
    async ({ status, label }) => {
      const item = generation(status)
      const onRegenerate = vi.fn()
      render(
        <ImageGenerationCard
          generation={item}
          onDetails={vi.fn()}
          onRegenerate={onRegenerate}
        />
      )
      await userEvent.click(screen.getByRole('button', { name: label }))
      expect(onRegenerate).toHaveBeenCalledExactlyOnceWith(item)
    }
  )

  test.each(['submitting', 'unknown', 'archive_failed'] as const)(
    'never offers a billable retry for $status',
    async (status) => {
      const item = { ...generation(status), assets: [] }
      const onDetails = vi.fn()
      render(
        <ImageGenerationCard
          generation={item}
          onDetails={onDetails}
          onRegenerate={vi.fn()}
        />
      )
      expect(
        screen.queryByRole('button', { name: 'Generate again' })
      ).not.toBeInTheDocument()
      expect(
        screen.queryByRole('button', { name: 'Retry generation' })
      ).not.toBeInTheDocument()
      await userEvent.click(
        screen.getByRole('button', { name: 'View details' })
      )
      expect(onDetails).toHaveBeenCalledWith(item)
    }
  )
})

describe('image generation batch details', () => {
  test('names only the verified reference position and format and explains how to replace it', () => {
    render(
      <ImageGenerationDetails
        generation={{
          ...generation('failed'),
          image_error: {
            reason: 'reference_format_unsupported',
            params: { reference_index: 2, detected: 'gif' },
          },
        }}
        refreshing={false}
        onClose={vi.fn()}
        onRegenerate={vi.fn()}
        onDelete={vi.fn()}
        onRefresh={vi.fn()}
      />
    )
    expect(
      screen.getByText('Reference image 2 is in an unsupported format (GIF).')
    ).toBeVisible()
    expect(
      screen.getByText(/export it as a single-frame JPG or PNG/)
    ).toBeVisible()
  })

  test('translates saved reference facts when the reader changes language and copies the original request ID', async () => {
    const user = userEvent.setup()
    const item = {
      ...generation('failed'),
      image_error: {
        reason: 'reference_mime_mismatch' as const,
        params: {
          reference_index: 2,
          declared: 'png' as const,
          detected: 'jpeg' as const,
        },
      },
    }
    const props = {
      generation: item,
      refreshing: false,
      onClose: vi.fn(),
      onRegenerate: vi.fn(),
      onDelete: vi.fn(),
      onRefresh: vi.fn(),
    }
    i18next.addResourceBundle('zh', 'translation', zh.translation)
    i18next.addResourceBundle('ja', 'translation', ja.translation)
    try {
      await i18next.changeLanguage('zh')
      render(<ImageGenerationDetails {...props} />)
      expect(
        screen.getByText('第 2 张参考图上传时被标成 PNG，实际内容是 JPG。')
      ).toBeVisible()
      await act(() => i18next.changeLanguage('en'))
      expect(
        screen.getByText(
          'Reference image 2 was labeled PNG, but the file is JPG.'
        )
      ).toBeVisible()
      await act(() => i18next.changeLanguage('ja'))
      expect(
        screen.getByText(
          '2 枚目の参照画像には PNG と表示されていますが、実際の形式は JPG です。'
        )
      ).toBeVisible()
      await user.click(
        screen.getByRole('button', { name: 'リクエスト ID をコピー' })
      )
      expect(await navigator.clipboard.readText()).toBe(item.request_id)
    } finally {
      await act(() => i18next.changeLanguage('en'))
    }
  })

  test('shows a reference cause with no position under a checking task without asking for replacements', () => {
    render(
      <ImageGenerationDetails
        generation={{
          ...generation('submitting'),
          assets: [],
          execution_state: 'unknown',
          image_error: { reason: 'reference_format_unsupported' },
        }}
        refreshing={false}
        onClose={vi.fn()}
        onRegenerate={vi.fn()}
        onDelete={vi.fn()}
        onRefresh={vi.fn()}
      />
    )
    const state = screen.getByText(
      /We are checking whether any images were saved/
    )
    const cause = screen.getByText(
      'A reference image has an unsupported format.'
    )
    expect(
      state.compareDocumentPosition(cause) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
    expect(
      screen.queryByText(/export it as|replace the original/i)
    ).not.toBeInTheDocument()
  })

  test.each(['failed', 'unknown'] as const)(
    'shows the local file error and respects %s task status',
    (status) => {
      render(
        <ImageGenerationCard
          generation={{
            ...generation(status),
            assets: [],
            image_error: { reason: 'image_local_file_required' },
            error_message: 'Untrusted provider details',
          }}
          onDetails={vi.fn()}
          onRegenerate={vi.fn()}
        />
      )
      expect(
        screen.getByText(
          'The image service cannot access files on your device.'
        )
      ).toBeVisible()
      expect(
        screen.queryByText('Untrusted provider details')
      ).not.toBeInTheDocument()
      if (status === 'failed') {
        expect(
          screen.getByText(/Run local projects on your device/)
        ).toBeVisible()
      } else {
        expect(
          screen.queryByText(/Run local projects on your device/)
        ).not.toBeInTheDocument()
        expect(
          screen.getByText(/The generation result could not be confirmed/)
        ).toBeVisible()
      }
    }
  )

  test.each([
    [
      'image_result_missing',
      'The image service reported generation activity. No image was available to deliver.',
    ],
    [
      'image_upstream_quota_exhausted',
      'The upstream account reported insufficient image generation quota.',
    ],
  ] as const)(
    'shows %s as a cause while the task outcome is unknown',
    (reason, message) => {
      render(
        <ImageGenerationCard
          generation={{
            ...generation('unknown'),
            assets: [],
            image_error: { reason },
          }}
          onDetails={vi.fn()}
          onRegenerate={vi.fn()}
        />
      )
      expect(screen.getByText(message)).toBeVisible()
      expect(
        screen.getByText(/The generation result could not be confirmed/)
      ).toBeVisible()
    }
  )

  test('shows the safe failure reason and support request ID without raw upstream text', () => {
    render(
      <ImageGenerationDetails
        generation={{
          ...generation('failed'),
          assets: [],
          error_code: 'upstream_content_policy',
          error_message:
            'Provider policy rejected this request. Visit https://provider.example/advertisement',
        }}
        refreshing={false}
        onClose={vi.fn()}
        onRegenerate={vi.fn()}
        onDelete={vi.fn()}
        onRefresh={vi.fn()}
      />
    )
    expect(screen.getByText('Content safety warning')).toBeVisible()
    expect(screen.queryByText('Failure reason')).not.toBeInTheDocument()
    expect(
      screen.getByText(
        'This image request was blocked because it did not pass the content safety review. Review and revise your prompt or reference images before submitting it again. If you submit violating content again or try to bypass the review, your platform account may be suspended.'
      )
    ).toBeVisible()
    expect(screen.getByText('Request ID')).toBeVisible()
    expect(screen.getByText('request-1')).toBeVisible()
    expect(
      screen.queryByText(/Provider policy|provider\.example/)
    ).not.toBeInTheDocument()
  })

  test.each([
    [
      'image_service_unavailable',
      'The image service is temporarily unavailable.',
    ],
    ['image_rate_limited', 'The image service rate-limited this request.'],
    ['image_request_timeout', 'The image request timed out.'],
  ])(
    'shows a safe %s cause without encouraging an uncertain request to be resent',
    (code, reason) => {
      render(
        <ImageGenerationDetails
          generation={{
            ...generation('unknown'),
            assets: [],
            error_code: code,
          }}
          refreshing={false}
          onClose={vi.fn()}
          onRegenerate={vi.fn()}
          onDelete={vi.fn()}
          onRefresh={vi.fn()}
        />
      )
      expect(
        screen.getByText(
          'The generation result could not be confirmed. Please contact support before submitting again.'
        )
      ).toBeVisible()
      expect(screen.getByText(reason)).toBeVisible()
      expect(
        screen.queryByText(/Please try again later|Try another model/)
      ).not.toBeInTheDocument()
      expect(
        screen.queryByRole('button', { name: 'Retry generation' })
      ).not.toBeInTheDocument()
    }
  )

  test.each(['zhCN', 'zhTW'])(
    'renders dates and quota without crashing in %s',
    async (language) => {
      const originalCurrency = useSystemConfigStore.getState().config.currency
      useSystemConfigStore.getState().setConfig({
        currency: {
          ...originalCurrency,
          quotaDisplayType: 'USD',
          quotaPerUnit: 500_000,
          usdExchangeRate: 1,
        },
      })
      await i18next.changeLanguage(language)
      try {
        render(
          <ImageGenerationDetails
            generation={generation()}
            refreshing={false}
            onClose={vi.fn()}
            onRegenerate={vi.fn()}
            onDelete={vi.fn()}
            onRefresh={vi.fn()}
          />
        )
        expect(
          screen.getByRole('dialog', { name: 'Image details' })
        ).toBeVisible()
        expect(screen.getByText('$0.04')).toBeVisible()
      } finally {
        await i18next.changeLanguage('en')
        useSystemConfigStore.getState().setConfig({
          currency: originalCurrency,
        })
      }
    }
  )

  test('formats quota units as the configured billing currency', async () => {
    const originalCurrency = useSystemConfigStore.getState().config.currency
    try {
      useSystemConfigStore.getState().setConfig({
        currency: {
          ...originalCurrency,
          quotaDisplayType: 'CNY',
          quotaPerUnit: 500_000,
          usdExchangeRate: 7,
        },
      })
      render(
        <ImageGenerationDetails
          generation={generation()}
          refreshing={false}
          onClose={vi.fn()}
          onRegenerate={vi.fn()}
          onDelete={vi.fn()}
          onRefresh={vi.fn()}
        />
      )
      expect(screen.getByText(/0\.28/)).toBeVisible()

      useSystemConfigStore.getState().setConfig({
        currency: {
          ...originalCurrency,
          quotaDisplayType: 'TOKENS',
          quotaPerUnit: 500_000,
        },
      })
      await waitFor(() => expect(screen.getByText('$0.04')).toBeVisible())
    } finally {
      useSystemConfigStore.getState().setConfig({
        currency: originalCurrency,
      })
    }
  })

  test('preserves every preview and download in asset order and clearly deletes a whole batch', async () => {
    const item = generation()
    const onDelete = vi.fn()
    render(
      <ImageGenerationDetails
        generation={item}
        refreshing={false}
        onClose={vi.fn()}
        onRegenerate={vi.fn()}
        onDelete={onDelete}
        onRefresh={vi.fn()}
      />
    )

    expect(
      screen
        .getAllByRole('link', { name: /^Preview / })
        .map((link) => link.getAttribute('href'))
    ).toEqual(['/content-0.png', '/content-1.png', '/content-2.png'])
    expect(
      screen
        .getAllByRole('button', { name: /^imageStudio.download / })
        .map((link) => link.getAttribute('href'))
    ).toEqual(['/download-0.png', '/download-1.png', '/download-2.png'])
    expect(screen.getByText('Quota used')).toBeVisible()
    expect(screen.getByText('$0.04')).toBeVisible()
    await userEvent.click(
      screen.getByRole('button', { name: 'Delete this batch' })
    )
    expect(onDelete).toHaveBeenCalledExactlyOnceWith(item)
  })

  test('checks uncertain submissions without generating again', async () => {
    const onRefresh = vi.fn()
    render(
      <ImageGenerationDetails
        generation={{ ...generation('unknown'), assets: [] }}
        refreshing={false}
        onClose={vi.fn()}
        onRegenerate={vi.fn()}
        onDelete={vi.fn()}
        onRefresh={onRefresh}
      />
    )
    await userEvent.click(screen.getByRole('button', { name: 'Check status' }))
    expect(onRefresh).toHaveBeenCalledOnce()
    expect(
      screen.queryByRole('button', { name: 'Generate again' })
    ).not.toBeInTheDocument()
  })
})

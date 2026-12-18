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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterAll, afterEach, beforeEach, expect, test, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh.json'
import { getCurrentHost } from '@/lib/host-scope'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { UsageLog } from '../../data/schema'
import type { LogOtherData } from '../../types'
import { useCommonLogsColumns } from '../columns/common-logs-columns'

vi.mock('@lobehub/icons', () => ({}))
vi.hoisted(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})
afterAll(() => vi.unstubAllGlobals())

function makeLog(other: LogOtherData, type = 2, content = ''): UsageLog {
  return {
    id: 1,
    user_id: 1,
    created_at: 1,
    type,
    content,
    username: 'user',
    token_name: 'token',
    model_name: 'wan2.5-i2v-preview',
    quota: 5000,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 1,
    channel_name: '',
    token_id: 1,
    group: 'default',
    ip: '',
    other: JSON.stringify(other),
    request_id: 'req-1',
    upstream_request_id: '',
  }
}

function DetailPreview(props: {
  other: LogOtherData
  isAdmin: boolean
  type?: number
  content?: string
}) {
  // oxlint-disable-next-line react/incompatible-library -- Exercise TanStack Table directly in the test fixture.
  const table = useReactTable({
    data: [makeLog(props.other, props.type, props.content)],
    columns: useCommonLogsColumns(props.isAdmin, false),
    getCoreRowModel: getCoreRowModel(),
  })
  const cell = table
    .getRowModel()
    .rows[0].getAllCells()
    .find((item) => item.column.id === 'content')
  if (!cell) throw new Error('The log must have a content column')
  return flexRender(cell.column.columnDef.cell, cell.getContext())
}
const plugin = {
  key: 'incho',
  name: 'Incho',
  version: '1.0.1',
  author: { name: 'Plugin maintainer' },
}
const previousConfig = useSystemConfigStore.getState().config
let client: QueryClient
const i18n = createInstance()
beforeEach(async () => {
  await i18n.init({
    lng: 'en',
    resources: { en },
    interpolation: { escapeValue: false },
  })
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(STATUS_QUERY_KEY, {}, { updatedAt: Date.now() + 60_000 })
  client.setQueryData(
    ['pricing', getCurrentHost(), useAuthStore.getState().auth.user?.id],
    { data: [], vendors: [] },
    { updatedAt: Date.now() + 60_000 }
  )
})
afterEach(() => {
  client.clear()
  useSystemConfigStore.getState().setConfig(previousConfig)
})
function renderPreview(
  other: LogOtherData,
  isAdmin = true,
  type?: number,
  content?: string
) {
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <DetailPreview
          other={other}
          isAdmin={isAdmin}
          type={type}
          content={content}
        />
      </QueryClientProvider>
    </I18nextProvider>
  )
  return screen.getByRole('button', { name: /./ })
}

test('keeps log details open when the parent refreshes with unchanged data', async () => {
  const other = { model_price: 0.25 }
  const wrapper = ({ children }: { children: React.ReactNode }) => (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    </I18nextProvider>
  )
  const { rerender } = render(<DetailPreview other={other} isAdmin />, {
    wrapper,
  })
  fireEvent.click(screen.getByRole('button', { name: 'Per-call · $0.25' }))
  expect(await screen.findByRole('dialog')).toBeVisible()
  rerender(<DetailPreview other={other} isAdmin />)
  expect(screen.getByRole('dialog')).toBeVisible()
})

test('shows the cache-read display price while preserving the recorded charge in customer log details', async () => {
  const actualExpression = 'tier("standard", cr * 10)'
  const preview = renderPreview(
    {
      billing_mode: 'tiered_expr',
      expr_b64: btoa('tier("standard", cr * 2)'),
      matched_tier: 'standard',
      cache_tokens: 1000,
      admin_info: { actual_expr_b64: btoa(actualExpression) },
    },
    false
  )

  expect(preview).toHaveTextContent('Cache $2')
  fireEvent.click(preview)
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('$2/M')).toBeVisible()
  expect(dialog.getByText('Total Cost').nextElementSibling).toHaveTextContent(
    '$0.01'
  )
  expect(dialog.queryByText('$0.002')).not.toBeInTheDocument()
  expect(dialog.queryByText(/\$10(?:\/M|\.0000)/)).not.toBeInTheDocument()
  expect(dialog.queryByText(actualExpression)).not.toBeInTheDocument()
})

test.each([
  {
    name: 'fixed expression zero price',
    other: {
      billing_mode: 'tiered_expr',
      billing_unit: 'request' as const,
      fixed_price: 0,
      matched_tier: 'free',
      expr_b64: btoa('tier("free", fixed(0))'),
    },
    expected: 'free · Per-call $0/request',
  },
  {
    name: 'fixed expression trace outside the display grammar',
    other: {
      billing_mode: 'tiered_expr',
      billing_unit: 'request' as const,
      fixed_price: 0.01,
      matched_tier: 'priority',
      expr_b64: btoa(
        'param("fast") == true ? tier("priority", fixed(0.01)) : tier("tokens", p * 2)'
      ),
    },
    expected: 'priority · Per-call $0.01/request',
  },
  {
    name: 'parsed token expression',
    other: {
      billing_mode: 'tiered_expr',
      matched_tier: 'standard',
      expr_b64: btoa('tier("standard", p * 2 + c * 10)'),
    },
    expected: 'standard · $2 / $10/M',
  },
  {
    name: 'per-call',
    other: { model_price: 0.25 },
    expected: 'Per-call · $0.25',
  },
  {
    name: 'standard',
    other: { model_ratio: 1, completion_ratio: 2 },
    expected: 'Standard · $2 / $4/M',
  },
  {
    name: 'zero price fallback',
    other: { model_price: 0, group_ratio: 1 },
    expected: 'Group Ratio 1x',
  },
  { name: 'missing price fallback', other: {}, expected: '—' },
])('$name stays visible without a plugin counter', ({ other, expected }) => {
  const preview = renderPreview({
    ...other,
    admin_info: { task_plugin: plugin },
  })
  expect(preview.textContent).toBe(expected)
})

test('shows fixed video prices per second from the explicit billing unit', () => {
  const preview = renderPreview({
    model_price: 0.25,
    billing_unit: 'second',
  })
  expect(preview.textContent).toBe('Per Second · $0.25/second')
  fireEvent.click(preview)
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByText('Per Second')).toBeVisible()
  expect(dialog.getByText('$0.25/second')).toBeVisible()
})

test.each([
  {
    tier: 'standard',
    billingUnit: 'token' as const,
    fixedPrice: undefined,
    expected: 'Dynamic Pricing · standard',
  },
  {
    tier: 'long_context',
    billingUnit: 'token' as const,
    fixedPrice: undefined,
    expected: 'Dynamic Pricing · long_context',
  },
  {
    tier: 'free_small_output',
    billingUnit: 'request' as const,
    fixedPrice: 0,
    expected: 'free_small_output · Per-call $0/request',
  },
])(
  'nested expression preserves the recorded $tier settlement in the list',
  ({ tier, billingUnit, fixedPrice, expected }) => {
    const expression = `len <= 272000
      ? (c > 5
        ? tier("standard", p * 2 + c * 10 + cr * 0.1 + cc * 2.5)
        : tier("free_small_output", fixed(0)))
      : (c > 5
        ? tier("long_context", p * 5 + c * 22.5 + cr * 0.5)
        : tier("free_small_output", fixed(0)))`
    const preview = renderPreview({
      billing_mode: 'tiered_expr',
      billing_unit: billingUnit,
      fixed_price: fixedPrice,
      matched_tier: tier,
      expr_b64: btoa(expression),
    })
    expect(preview.textContent).toBe(expected)
  }
)

test.each([
  { name: 'missing expression', expr: undefined },
  { name: 'invalid encoded expression', expr: '%' },
  {
    name: 'tier absent from the parsed expression',
    expr: btoa('tier("different", p * 99 + c * 99)'),
  },
])(
  'token pricing with $name preserves the saved tier without guessing prices',
  ({ expr }) => {
    const preview = renderPreview({
      billing_mode: 'tiered_expr',
      matched_tier: 'recorded',
      expr_b64: expr,
    })
    expect(preview.textContent).toBe('Dynamic Pricing · recorded')
  }
)

test.each([false, true])(
  'dynamic pricing without a saved tier uses a localized neutral fallback for task=%s',
  async (isTask) => {
    i18n.addResourceBundle('zh', 'translation', zh.translation)
    const preview = renderPreview({
      is_task: isTask,
      billing_mode: 'tiered_expr',
      expr_b64: btoa(
        isTask
          ? 'tier("base", u("clips") * 0.25)'
          : 'tier("base", p * 2 + c * 10)'
      ),
    })
    expect(preview.textContent).toBe(
      'Dynamic Pricing · Special billing expression'
    )
    await act(() => i18n.changeLanguage('zh'))
    expect(
      screen.getByRole('button', { name: '动态计费 · 特殊计费表达式' })
    ).toBeVisible()
  }
)

test('top-up content_parts render in the viewer language', async () => {
  i18n.addResourceBundle('zh', 'translation', {
    'Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}':
      '在线充值成功，充值额度：{{quota}}，支付金额：{{amount}}',
  })
  await i18n.changeLanguage('zh')
  const preview = renderPreview(
    {
      content_parts: [
        {
          key: 'Online top-up succeeded, amount added: {{quota}}, payment amount: {{amount}}',
          params: { quota: '$10.000000', amount: '10.00' },
        },
      ],
    },
    false,
    1
  )
  expect(preview.textContent).toBe(
    '在线充值成功，充值额度：$10.000000，支付金额：10.00'
  )
})

test('an image attempt shows the same localized cause in the user list and detail', async () => {
  const key =
    'On this attempt, the format label of reference image {{index}} did not match the file.'
  const preview = renderPreview(
    { content_parts: [{ key, params: { index: 2 } }] },
    false,
    5,
    'On this attempt, the format label of reference image 2 did not match the file.'
  )
  expect(preview).toHaveTextContent('reference image 2')
  i18n.addResourceBundle('zh', 'translation', zh.translation)
  await act(() => i18n.changeLanguage('zh'))
  const translated = zh.translation[key].replace('{{index}}', '2')
  const localizedPreview = screen.getByRole('button', { name: translated })
  expect(localizedPreview).toBeVisible()
  fireEvent.click(localizedPreview)
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText(translated)).toBeVisible()
  expect(dialog.getByText('req-1')).toBeVisible()
})

test.each([
  [
    'This attempt could not use the image field with the generation endpoint.',
    '这次文生图请求里带了参考图。如需使用参考图，请切换到图片编辑。',
  ],
  [
    'This request included a reference image in text-to-image mode. To use it, switch to image editing.',
    '这次文生图请求里带了参考图。如需使用参考图，请切换到图片编辑。',
  ],
  [
    'This model cannot edit just the selected area. Upload only the original image and describe what you want to change.',
    '这个模型暂时不能只修改涂选的区域。你可以只上传原图，用文字说明想改哪里。',
  ],
])('localizes the image attempt in the user log: %s', async (key, message) => {
  i18n.addResourceBundle('zh', 'translation', zh.translation)
  await i18n.changeLanguage('zh')
  const preview = renderPreview({ content_parts: [{ key }] }, false, 5, key)
  expect(preview).toHaveTextContent(message)
})

test('shows the image model chat rejection in Chinese in the admin log details', async () => {
  const key =
    'This image model cannot be used in chat mode. Switch to image generation mode or use Image Studio.'
  i18n.addResourceBundle('zhCN', 'translation', zh.translation)
  await i18n.changeLanguage('zhCN')
  const preview = renderPreview(
    { request_path: '/v1/chat/completions', content_parts: [{ key }] },
    true,
    5,
    key
  )
  fireEvent.click(preview)
  const dialog = within(await screen.findByRole('dialog'))
  expect(
    dialog.getByText(
      '当前生图模型不支持聊天模式。请切换到「图片生成」模式，或直接使用本站的「图片工作室」生图。'
    )
  ).toBeVisible()
})

test('explains a Responses image rejection in the usage log', async () => {
  i18n.addResourceBundle('zh', 'translation', zh.translation)
  await i18n.changeLanguage('zh')
  const preview = renderPreview(
    {
      request_path: '/v1/responses',
      image_error: { reason: 'chat_endpoint_unsupported' },
    },
    true,
    5,
    'image_endpoint_unsupported'
  )
  expect(preview).toHaveTextContent('当前生图模型不支持聊天模式')
  expect(preview).toHaveTextContent('请在工具里切换到「图片生成」模式')
  fireEvent.click(preview)
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('chat_endpoint_unsupported')).toBeVisible()
  expect(dialog.getByText(/^请在工具里切换.*图片工作室/)).toBeVisible()
})

test('quota saturation remains first and only billing adds to the counter', () => {
  const preview = renderPreview({
    model_price: 0.25,
    admin_info: {
      task_plugin: plugin,
      quota_saturation: {
        op: 'round',
        kind: 'overflow',
        original: 3e9,
        clamped: 2147483647,
      },
    },
  })
  expect(preview.textContent).toBe('Quota clamped+1')
})

test.each([true, false])(
  'plugin information in the opened dialog respects admin=%s',
  async (isAdmin) => {
    const preview = renderPreview(
      { model_price: 0.25, admin_info: { task_plugin: plugin } },
      isAdmin
    )
    expect(preview.textContent).toBe('Per-call · $0.25')
    fireEvent.click(preview)
    const dialog = within(await screen.findByRole('dialog'))
    if (isAdmin) {
      expect(dialog.getByText('Incho')).toBeVisible()
      expect(dialog.getByText('1.0.1')).toBeVisible()
      expect(dialog.getByText('Plugin maintainer')).toBeVisible()
    } else {
      expect(dialog.queryByText('Incho')).not.toBeInTheDocument()
      expect(dialog.queryByText('Plugin maintainer')).not.toBeInTheDocument()
    }
  }
)

test.each([
  {
    expression: 'tier("music", u("clips") * 0.25)',
    tier: 'music',
    expected: 'music · clips $0.25/unit',
  },
  {
    expression:
      'u("mode") == "pro" ? tier("pro", u("seconds") * 0.8) : tier("std", u("seconds") * 0.4)',
    tier: 'pro',
    expected: 'pro · seconds $0.8/second',
  },
  {
    expression: 'tier("tokens", u("tokens") * 9.8 / 1000000)',
    tier: 'tokens',
    expected: 'tokens · tokens $9.8/1M token',
  },
  {
    expression: 'tier("free", u("clips") * 0)',
    tier: 'free',
    expected: 'free · clips $0/unit',
  },
  {
    expression: 'tier("mixed", 0.1 + u("clips") * 0.25 + u("units") * 0.14)',
    tier: 'mixed',
    expected:
      'mixed · clips $0.25/unit · units $0.14/credit · Additional charge $0.1/request',
  },
])(
  'task expression $tier shows its recorded unit price',
  ({ expression, tier, expected }) => {
    client.setQueryData(
      ['pricing', getCurrentHost(), useAuthStore.getState().auth.user?.id],
      {
        data: [
          {
            model_name: 'wan2.5-i2v-preview',
            billing_expr: 'tier("current", u("clips") * 99)',
            billing_usage_schema: {
              clips: { type: 'number', unit: 'count' },
              seconds: { type: 'number', unit: 'second' },
              tokens: { type: 'number', unit: 'token' },
              units: { type: 'number', unit: 'credit' },
              mode: { enum: ['pro', 'std'] },
            },
          },
        ],
        vendors: [],
      }
    )
    const preview = renderPreview({
      is_task: true,
      billing_mode: 'tiered_expr',
      expr_b64: Buffer.from(expression).toString('base64'),
      matched_tier: tier,
      model_price: 0,
      admin_info: { task_plugin: plugin },
    })
    expect(preview.textContent).toBe(expected)
  }
)

test('task log prices use localized unit labels from pricing metadata', async () => {
  client.setQueryData(
    ['pricing', getCurrentHost(), useAuthStore.getState().auth.user?.id],
    {
      data: [
        {
          model_name: 'wan2.5-i2v-preview',
          billing_usage_schema: {
            images: {
              type: 'number',
              unit: 'count',
              unitLabel: { en: 'image', zh: '张' },
            },
          },
        },
      ],
      vendors: [],
    }
  )
  const preview = renderPreview({
    is_task: true,
    billing_mode: 'tiered_expr',
    expr_b64: btoa('tier("images", u("images") * 0.25)'),
    matched_tier: 'images',
  })
  expect(preview).toHaveTextContent('images · images $0.25/image')
  await act(() => i18n.changeLanguage('zh-CN'))
  expect(
    screen.getByRole('button', { name: /images · images/ })
  ).toHaveTextContent('images · images $0.25/张')
})

test('task log prices select the executing provider’s schema', () => {
  client.setQueryData(
    ['pricing', getCurrentHost(), useAuthStore.getState().auth.user?.id],
    {
      data: [
        {
          model_name: 'wan2.5-i2v-preview',
          billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
          billing_plugin_variants: [
            {
              plugin_key: 'beta',
              plugin_name: 'Beta',
              billing_expr: 'tier("images", u("images") * 0.25)',
              billing_usage_schema: {
                images: {
                  type: 'number',
                  unit: 'count',
                  unitLabel: { en: 'image' },
                },
              },
            },
          ],
        },
      ],
      vendors: [],
    }
  )
  const preview = renderPreview({
    is_task: true,
    billing_mode: 'tiered_expr',
    expr_b64: btoa('tier("images", u("images") * 0.25)'),
    matched_tier: 'images',
    admin_info: {
      task_plugin: { key: 'beta', name: 'Beta', version: '1.0.0' },
    },
  })
  expect(preview).toHaveTextContent('images · images $0.25/image')
})

test.each(['missing schema', 'unsupported expression', 'unknown tier'])(
  'task pricing with %s preserves the saved tier without guessing prices',
  (scenario) => {
    if (scenario !== 'missing schema') {
      client.setQueryData(
        ['pricing', getCurrentHost(), useAuthStore.getState().auth.user?.id],
        {
          data: [
            {
              model_name: 'wan2.5-i2v-preview',
              billing_usage_schema: {
                clips: { type: 'number', unit: 'count' },
              },
            },
          ],
          vendors: [],
        }
      )
    }
    const expression =
      scenario === 'unsupported expression'
        ? 'tier("music", max(u("clips"), 1) * 0.25)'
        : 'tier("music", u("clips") * 0.25)'
    const preview = renderPreview({
      is_task: true,
      billing_mode: 'tiered_expr',
      expr_b64: Buffer.from(expression).toString('base64'),
      matched_tier: scenario === 'unknown tier' ? 'old' : 'music',
    })
    expect(preview.textContent).toBe(
      `Dynamic Pricing · ${scenario === 'unknown tier' ? 'old' : 'music'}`
    )
  }
)

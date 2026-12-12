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
import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { usageLogSchema } from '../../data/schema'
import type { LogOtherData } from '../../types'
import { DetailsDialog } from '../dialogs/details-dialog'

const { copyToClipboard } = vi.hoisted(() => ({
  copyToClipboard: vi.fn().mockResolvedValue(true),
}))
vi.mock('@/lib/copy-to-clipboard', () => ({ copyToClipboard }))

const clients: QueryClient[] = []
const diagnostic = {
  message: '图片服务返回明确失败 Authorization: [redacted]',
  type: 'upstream_error',
  code: 'image_provider_error',
  status_code: 502,
  truncated: false,
}

function renderDetails(
  isAdmin: boolean,
  error:
    | NonNullable<LogOtherData['admin_info']>['image_upstream_error']
    | null = diagnostic,
  isRoot = false,
  imageError?: unknown
): void {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  client.setQueryData(['status'], {}, { updatedAt: Date.now() + 60_000 })
  render(
    <QueryClientProvider client={client}>
      <DetailsDialog
        log={usageLogSchema.parse({
          id: 1,
          user_id: 7,
          created_at: 1,
          type: 5,
          content: 'image provider request failed',
          other: JSON.stringify({
            image_error: imageError,
            admin_info: { image_upstream_error: error ?? undefined },
          }),
        })}
        isAdmin={isAdmin}
        isRoot={isRoot}
        open
        onOpenChange={() => undefined}
      />
    </QueryClientProvider>
  )
}

afterEach(() => {
  for (const client of clients) client.clear()
  clients.length = 0
})

test.each([false, true])(
  'shows and copies sanitized diagnostics for admin/root (root=%s)',
  (isRoot) => {
    renderDetails(true, diagnostic, isRoot)
    expect(screen.getByText('Image upstream error details')).toBeVisible()
    expect(screen.getByText(diagnostic.message)).toBeVisible()
    expect(screen.getByText('image_provider_error')).toBeVisible()
    expect(screen.getByText('502')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Copy error details' }))
    expect(copyToClipboard).toHaveBeenCalledWith(
      JSON.stringify(diagnostic, null, 2)
    )
  }
)

test('hides admin diagnostics and their copy action from a customer', () => {
  renderDetails(false)
  expect(
    screen.queryByText('Image upstream error details')
  ).not.toBeInTheDocument()
  expect(screen.queryByText(diagnostic.message)).not.toBeInTheDocument()
  expect(screen.queryByText('image_provider_error')).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Copy error details' })
  ).not.toBeInTheDocument()
})

test('supports structured-only diagnostics and marks truncated details', () => {
  renderDetails(true, { status_code: 502, truncated: true })
  expect(screen.getByText('502')).toBeVisible()
  expect(screen.getByText('Error details were truncated.')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Copy error details' }))
  expect(copyToClipboard).toHaveBeenCalledWith(
    JSON.stringify({ status_code: 502, truncated: true }, null, 2)
  )
})

test('does not show diagnostic controls for an older log without the field', () => {
  renderDetails(true, null)
  expect(
    screen.queryByText('Image upstream error details')
  ).not.toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Copy error details' })
  ).not.toBeInTheDocument()
})

test('uses the recorded image error reason and keeps the upstream details in the copy action', () => {
  const imageError = { reason: 'response_format_b64_only' }
  const upstream = {
    message:
      "Field 'response_format' only accepts 'b64_json'. Use that value or omit the field.",
    type: 'invalid_request_error',
    code: 'invalid_request',
    status_code: 400,
    truncated: false,
  }
  renderDetails(true, upstream, false, imageError)
  expect(
    screen.getByText('Set response_format to b64_json or omit the field.')
  ).toBeVisible()
  expect(screen.getByText(imageError.reason)).toBeVisible()
  expect(screen.getByText('400')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Copy error details' }))
  expect(copyToClipboard).toHaveBeenCalledWith(
    JSON.stringify({ image_error: imageError, ...upstream }, null, 2)
  )
})

test('shows transport and logical status separately for a terminal image stream', () => {
  const streamFailure = {
    code: 'image_request_timeout',
    status_code: 200,
    logical_status_code: 502,
    phase: 'poll',
    truncated: false,
  } as const
  renderDetails(true, streamFailure)
  expect(screen.getByText('200')).toBeVisible()
  expect(screen.getByText('502')).toBeVisible()
  expect(screen.getByText('Waiting for image result')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Copy error details' }))
  expect(copyToClipboard).toHaveBeenCalledWith(
    JSON.stringify(streamFailure, null, 2)
  )
})

test('gives the log owner a recovery step without exposing API parameters', () => {
  renderDetails(false, diagnostic, false, {
    reason: 'response_format_b64_only',
  })
  expect(
    screen.getByText(
      'This image attempt failed because the service cannot use the tool’s image delivery settings. Share this message with the tool’s support team.'
    )
  ).toBeVisible()
  expect(screen.queryByText(/response_format|b64_json/)).not.toBeInTheDocument()
})

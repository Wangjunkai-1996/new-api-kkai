import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError } from 'axios'
import { expect, it, vi } from 'vitest'

import { serializeNotice, splitNotice } from '@/lib/announcement-images'
import { api } from '@/lib/api'

import { AnnouncementsSection } from '../content/announcements-section'

const url = `/api/notice/images/${'a'.repeat(64)}.jpg`
const second = `/api/notice/images/${'b'.repeat(64)}.jpg`

it('round trips the notice gallery without rewriting existing inline Markdown', () => {
  const content = 'News\n\n![graph](https://example.org/graph.png)'
  expect(splitNotice(serializeNotice(content, [url, second]))).toEqual({
    content,
    images: [url, second],
  })
  expect(splitNotice(serializeNotice('', [url]))).toEqual({
    content: '',
    images: [url],
  })
  expect(serializeNotice(content, [])).toBe(content)
})

it('shows each upload failure without exposing raw server messages', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post')
    .mockRejectedValueOnce({
      isAxiosError: true,
      response: {
        status: 403,
        data: { code: 'AUTH_ORIGIN_FORBIDDEN', message: 'internal detail' },
      },
    })
    .mockRejectedValueOnce({ isAxiosError: true, response: { status: 429 } })
    .mockRejectedValueOnce(new AxiosError('timeout', 'ECONNABORTED'))
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AnnouncementsSection enabled data='[]' />
    </QueryClientProvider>
  )
  await user.click(screen.getByRole('button', { name: 'Add Announcement' }))
  const picker = await screen.findByLabelText('Upload image', {
    selector: 'input',
  })
  const image = new File(['png'], 'photo.png', { type: 'image/png' })
  fireEvent.change(picker, { target: { files: [image, image, image] } })
  const alert = await screen.findByRole('alert')
  expect(alert).toHaveTextContent('page origin is not trusted')
  expect(alert).toHaveTextContent('Too many requests')
  expect(alert).toHaveTextContent('Image upload timed out')
  expect(alert).not.toHaveTextContent('internal detail')
})

it('preserves the full text and previous images on failed upload, then saves edited gallery URLs', async () => {
  const user = userEvent.setup()
  const content = '字'.repeat(500)
  const item = {
    id: 5,
    content,
    publishDate: '2026-12-26T08:30:00Z',
    type: 'success',
    images: [url],
  }
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: { url: second } } })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AnnouncementsSection enabled data={JSON.stringify([item])} />
    </QueryClientProvider>
  )
  await user.click(screen.getByRole('button', { name: 'Edit' }))
  const picker = await screen.findByLabelText('Upload image', {
    selector: 'input',
  })
  const invalid = new File(['bad'], 'bad.svg', { type: 'image/svg+xml' })
  fireEvent.change(picker, { target: { files: [invalid] } })
  expect(await screen.findByRole('alert')).toHaveTextContent('Choose a JPEG')
  expect(post).not.toHaveBeenCalled()
  expect(screen.getByAltText('Announcement image 1')).toHaveAttribute(
    'src',
    url
  )

  const image = new File(['png'], 'photo.png', { type: 'image/png' })
  fireEvent.change(picker, { target: { files: [invalid, image] } })
  expect(await screen.findByAltText('Announcement image 2')).toHaveAttribute(
    'src',
    second
  )
  expect(screen.getByRole('alert')).toHaveTextContent('Choose a JPEG')
  expect(post).toHaveBeenCalledTimes(1)
  const [path, body] = post.mock.calls[0]
  expect(path).toBe('/api/option/announcement_image')
  expect((body as FormData).get('file')).toBe(image)
  await user.click(screen.getByRole('button', { name: 'Remove image 1' }))
  await user.click(screen.getByRole('button', { name: 'Update' }))
  await user.click(screen.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  const request = put.mock.calls[0][1] as { key: string; value: string }
  expect(request.key).toBe('console_setting.announcements')
  expect(JSON.parse(request.value)).toEqual([
    { ...item, extra: '', images: [second] },
  ])
})

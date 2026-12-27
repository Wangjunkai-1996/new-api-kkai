import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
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

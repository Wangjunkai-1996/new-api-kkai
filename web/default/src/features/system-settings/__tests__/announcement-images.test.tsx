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

it('previews a new announcement without publishing and saves a seven-day reminder by default', async () => {
  const user = userEvent.setup()
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <AnnouncementsSection enabled data='[]' />
    </QueryClientProvider>
  )
  await user.click(screen.getByRole('button', { name: 'Add Announcement' }))
  await user.type(
    await screen.findByLabelText('Announcement title (optional)'),
    'Spring update'
  )
  await user.type(
    screen.getByPlaceholderText(
      'Enter announcement content (supports Markdown/HTML)'
    ),
    'New filters'
  )
  await user.click(screen.getByRole('button', { name: 'Preview popup' }))
  expect(
    await screen.findByRole('heading', { name: 'Spring update' })
  ).toBeVisible()
  expect(screen.getByText('New filters', { selector: 'p' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Got it!' }))
  expect(put).not.toHaveBeenCalled()
  await user.click(await screen.findByRole('button', { name: 'Add' }))
  await user.click(screen.getByRole('button', { name: 'Save Settings' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  const request = put.mock.calls[0][1] as { value: string }
  expect(JSON.parse(request.value)).toEqual([
    expect.objectContaining({
      title: 'Spring update',
      content: 'New filters',
      popupDays: 7,
      notificationId: expect.any(String),
    }),
  ])
})

it.each([false, true])(
  'changes the read key and past publication time only on explicit republication (%s)',
  async (resend) => {
    const user = userEvent.setup()
    const item = {
      id: 7,
      notificationId: 'original-notification',
      content: 'Announcement body',
      publishDate: '2020-06-07T04:30:00Z',
      popupDays: 3,
      type: 'default',
    }
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    render(
      <QueryClientProvider client={new QueryClient()}>
        <AnnouncementsSection enabled data={JSON.stringify([item])} />
      </QueryClientProvider>
    )
    await user.click(screen.getByRole('button', { name: 'Edit' }))
    await user.type(
      await screen.findByLabelText('Announcement title (optional)'),
      'New title'
    )
    if (resend) {
      await user.click(
        screen.getByRole('switch', { name: 'Remind readers again' })
      )
    }
    const start = Date.now()
    await user.click(screen.getByRole('button', { name: 'Update' }))
    await user.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const request = put.mock.calls[0][1] as { value: string }
    const [saved] = JSON.parse(request.value)
    expect(saved).toMatchObject({ title: 'New title', popupDays: 3, id: 7 })
    if (resend) {
      expect(saved.notificationId).not.toBe(item.notificationId)
      expect(Date.parse(saved.publishDate)).toBeGreaterThanOrEqual(start)
    } else {
      expect(saved).toMatchObject(item)
    }
  }
)

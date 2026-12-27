import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import {
  useAnnouncementFeed,
  useAnnouncementSync,
} from '@/hooks/use-announcement-feed'
import { reminderDelay, type Receipts } from '@/lib/announcements'
import { api } from '@/lib/api'
import { getCurrentHost } from '@/lib/host-scope'
import { useAuthStore } from '@/stores/auth-store'

import { AnnouncementHost } from './announcement-host'

const state = vi.hoisted(() => ({
  items: Array.from({ length: 4 }, (_, i) => ({
    readKey: `notice:${i}`,
    popupUntil: 0,
    content: `Message ${i}`,
  })),
  count: 4,
  tenant: 0,
  cached: false,
}))

vi.mock('@tanstack/react-router', async (original) => ({
  ...(await original<typeof import('@tanstack/react-router')>()),
  useRouterState: () => '/',
}))
vi.mock('@/features/site-config', () => ({
  useSiteConfig: () => ({
    data: { tenant_id: state.tenant, status: 'active' },
  }),
}))
vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({
    status: {
      announcements_enabled: true,
      announcements: state.items.slice(0, state.count),
    },
    loading: false,
    isPlaceholderData: state.cached,
  }),
}))

const guest = `announcements:${getCurrentHost()}:guest`
let client: QueryClient

function Wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>
}

beforeEach(() => {
  state.count = 4
  state.tenant = 0
  state.cached = false
  useAuthStore.getState().auth.reset('idle')
  client = new QueryClient({ defaultOptions: { mutations: { retryDelay: 0 } } })
})
afterEach(() => {
  client.clear()
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  vi.restoreAllMocks()
})

it('offers a hintless guest three pages, marking each read only on confirmation', async () => {
  const user = userEvent.setup()
  render(<AnnouncementHost />, { wrapper: Wrapper })
  expect(
    await screen.findByRole('heading', { name: 'Message 0' })
  ).toBeVisible()
  expect(screen.getByText('1 / 3')).toBeVisible()
  expect(JSON.parse(localStorage.getItem(guest) ?? 'null')).toEqual({
    'notice:3': { dismissed: true },
  })
  await user.click(screen.getByRole('button', { name: 'Next announcement' }))
  expect(screen.getByRole('heading', { name: 'Message 1' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Next announcement' }))
  expect(screen.getByRole('heading', { name: 'Message 2' })).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Got it!' }))
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(JSON.parse(localStorage.getItem(guest) ?? 'null')).toEqual({
    'notice:0': { read: true },
    'notice:1': { read: true },
    'notice:2': { read: true },
    'notice:3': { dismissed: true },
  })
})

it('allows browsing all announcements without marking the whole feed read', async () => {
  const user = userEvent.setup()
  state.count = 2
  render(<AnnouncementHost />, { wrapper: Wrapper })
  await user.click(
    await screen.findByRole('button', { name: 'All announcements' })
  )
  expect(localStorage.getItem(guest)).toBeNull()
  await user.click(screen.getByRole('button', { name: /Message 1/ }))
  expect(screen.getByRole('heading', { name: 'Message 1' })).toBeVisible()
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(JSON.parse(localStorage.getItem(guest) ?? 'null')).toEqual({
    'notice:0': { dismissed: true },
    'notice:1': { read: true },
  })
})

it('waits for live status and account history, then skips a page already read in the timeline', async () => {
  const user = userEvent.setup()
  state.cached = true
  const auth = useAuthStore.getState().auth
  auth.reset()
  auth.setUser({ id: 7, username: 'alice', role: 1 })
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { 'notice:0': { read: true } } },
  })
  vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true, data: { 'notice:2': { read: true } } },
  })
  const { rerender } = render(<AnnouncementHost />, { wrapper: Wrapper })
  expect(get).not.toHaveBeenCalled()
  state.cached = false
  rerender(<AnnouncementHost />)
  expect(
    await screen.findByRole('heading', { name: 'Message 1' })
  ).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'All announcements' }))
  await user.click(screen.getByRole('button', { name: /Message 2/ }))
  await user.click(screen.getByRole('button', { name: 'All announcements' }))
  await user.click(screen.getByRole('button', { name: 'Back to reading' }))
  await user.click(screen.getByRole('button', { name: 'Next announcement' }))
  expect(screen.getByRole('heading', { name: 'Message 3' })).toBeVisible()
})

it('hides the pager for a single page and snoozes the unread announcement for 24 hours', async () => {
  state.count = 1
  const user = userEvent.setup()
  render(<AnnouncementHost />, { wrapper: Wrapper })
  const later = await screen.findByRole('button', { name: 'Remind me later' })
  expect(screen.queryByText('1 / 1')).not.toBeInTheDocument()
  const start = Date.now()
  await user.click(later)
  const saved = JSON.parse(localStorage.getItem(guest) ?? 'null') as Receipts
  expect(saved['notice:0'].read).toBeUndefined()
  expect(saved['notice:0'].snoozedUntil).toBeGreaterThanOrEqual(
    start + reminderDelay
  )
  expect(saved['notice:0'].snoozedUntil).toBeLessThanOrEqual(
    Date.now() + reminderDelay
  )
})

function useSyncedFeed() {
  const feed = useAnnouncementFeed()
  useAnnouncementSync(feed)
  return feed
}

it('merges guest history on sign-in, persists newer reads made during a request and isolates accounts', async () => {
  const auth = useAuthStore.getState().auth
  auth.reset()
  auth.setUser({ id: 7, username: 'alice', role: 1 })
  const guestHistory = { 'notice:0': { dismissed: true } }
  localStorage.setItem(guest, JSON.stringify(guestHistory))
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: { success: true, data: { 'notice:1': { read: true } } },
    })
    .mockResolvedValue({ data: { success: true, data: {} } })
  let finish!: () => void
  const pending = new Promise<void>((resolve) => {
    finish = resolve
  })
  const put = vi
    .spyOn(api, 'put')
    .mockImplementationOnce(async () => {
      await pending
      return { data: { success: true, data: guestHistory } }
    })
    .mockResolvedValue({
      data: { success: true, data: { 'notice:0': { read: true } } },
    })
  const { result } = renderHook(useSyncedFeed, { wrapper: Wrapper })
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put.mock.calls[0][1]).toEqual({ userId: 7, changes: guestHistory })
  expect(localStorage.getItem(guest)).toBeNull()
  expect(result.current.receipts['notice:1']).toEqual({ read: true })
  act(() => result.current.record([state.items[0]], { read: true }))
  await waitFor(() =>
    expect(result.current.receipts['notice:0']).toEqual({ read: true })
  )
  expect(put).toHaveBeenCalledTimes(1)
  await act(async () => finish())
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  expect(put.mock.calls[1][1]).toEqual({
    userId: 7,
    changes: { 'notice:0': { read: true } },
  })
  await waitFor(() =>
    expect(localStorage.getItem(result.current.scope)).toBeNull()
  )
  act(() => auth.setUser({ id: 8, username: 'bob', role: 1 }))
  await waitFor(() => expect(result.current.ready).toBe(true))
  expect(result.current.receipts).toEqual({})
})

it('keeps unsynced reads on failure, retries only once, and replays on the next visit', async () => {
  const auth = useAuthStore.getState().auth
  auth.reset()
  auth.setUser({ id: 7, username: 'alice', role: 1 })
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: {} } })
  const put = vi.spyOn(api, 'put').mockRejectedValue(new Error('offline'))
  const { result, unmount } = renderHook(useSyncedFeed, { wrapper: Wrapper })
  await waitFor(() => expect(result.current.ready).toBe(true))
  const scope = result.current.scope
  act(() => result.current.record([state.items[1]], { read: true }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
  const changes = { 'notice:1': { read: true } }
  expect(JSON.parse(localStorage.getItem(scope) ?? 'null')).toEqual(changes)
  unmount()
  client.clear()
  put.mockResolvedValue({ data: { success: true, data: changes } })
  renderHook(useSyncedFeed, { wrapper: Wrapper })
  await waitFor(() => expect(localStorage.getItem(scope)).toBeNull())
  expect(put).toHaveBeenCalledTimes(3)
})

it('never loads platform announcements or private history on a tenant site', () => {
  state.tenant = 2
  useAuthStore.getState().auth.setUser({ id: 7, username: 'alice', role: 1 })
  const get = vi.spyOn(api, 'get')
  const { result } = renderHook(useSyncedFeed, { wrapper: Wrapper })
  expect(result.current.items).toEqual([])
  expect(result.current.ready).toBe(false)
  expect(get).not.toHaveBeenCalled()
})

import { afterEach, expect, it } from 'vitest'

import {
  claimPopup,
  mergeReceipts,
  popupQueue,
  popupRouteAllowed,
  reminderDelay,
} from './announcements'

const items = Array.from({ length: 8 }, (_, i) => ({
  readKey: `notice:${i}`,
  popupUntil: 0,
}))

afterEach(() => localStorage.clear())

it('filters before limiting the newest unread announcements and retires only excess eligible entries', () => {
  const { queue, overflow } = popupQueue(
    [
      { id: 42 },
      { readKey: 'notice:off' },
      { readKey: 'notice:expired', popupUntil: 100 },
      ...items,
    ],
    {
      'notice:0': { read: true },
      'notice:1': { dismissed: true },
      'notice:2': { snoozedUntil: 101 },
      'notice:3': { snoozedUntil: 100 },
    },
    100
  )
  expect(queue).toEqual(items.slice(3, 6))
  expect(overflow).toEqual(items.slice(6))
})

it('deduplicates across tabs and partial reloads without hiding newer announcements or blocking the next reminder', () => {
  const batch = items.slice(1, 4)
  expect(claimPopup('guest', batch, {}, 100).queue).toEqual(batch)
  const receipts = {
    'notice:1': { read: true },
    'notice:2': { snoozedUntil: reminderDelay + 150 },
  }
  expect(claimPopup('guest', batch, receipts, 200).queue).toEqual([])
  expect(claimPopup('guest', items.slice(0, 4), receipts, 300).queue).toEqual([
    items[0],
  ])
  expect(claimPopup('account', batch, {}, 300).queue).toEqual(batch)
  expect(
    claimPopup('guest', batch, receipts, reminderDelay + 150).queue
  ).toEqual(batch.slice(1))
})

it('merges stale updates in either order without undoing a read or shortening a deferral', () => {
  const first = {
    a: { read: true },
    b: { snoozedUntil: 70 },
    c: { dismissed: true },
  }
  const second = {
    a: { dismissed: true },
    b: { snoozedUntil: 120 },
    c: { snoozedUntil: 60 },
  }
  const expected = { ...first, b: { snoozedUntil: 120 } }
  expect(mergeReceipts(first, second)).toEqual(expected)
  expect(mergeReceipts(second, first)).toEqual(expected)
})

it('keeps critical flows clear', () => {
  for (const route of [
    '/sign-in',
    '/otp',
    '/invoices/new',
    '/profile/',
    '/wallet',
    '/console/topup',
    '/shop/checkout',
    '/shop/orders/42/pay',
    '/system-settings/content',
    '/503',
  ]) {
    expect(popupRouteAllowed(route)).toBe(false)
  }
  expect(popupRouteAllowed('/')).toBe(true)
  expect(popupRouteAllowed('/dashboard')).toBe(true)
  expect(popupRouteAllowed('/shop/products/42')).toBe(true)
})

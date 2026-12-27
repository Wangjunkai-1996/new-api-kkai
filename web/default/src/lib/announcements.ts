import type { AnnouncementItem } from '@/components/announcement-entry'
import { getPreviewText } from '@/features/dashboard/lib/text'

export type Receipt = {
  read?: boolean
  dismissed?: boolean
  snoozedUntil?: number
}
export type Receipts = Record<string, Receipt>

const popupLimit = 3
export const reminderDelay = 24 * 60 * 60 * 1000

export function announcementKey(item: AnnouncementItem) {
  if (item.readKey) return item.readKey
  if (item.id != null) return `id:${item.id}`
  // Preserve the legacy local fingerprint while paired with an older API.
  const text = JSON.stringify({
    publishDate: item.publishDate || '',
    content: item.content?.trim() || '',
    extra: item.extra?.trim() || '',
    type: item.type || '',
    title: item.title?.trim() || '',
    link: item.link?.trim() || '',
    images: item.images?.length ? item.images : undefined,
  })
  let hash = 0
  for (let i = 0; i < text.length; i++) {
    hash = (hash * 31 + text.charCodeAt(i)) | 0
  }
  return `hash:${hash.toString(36)}`
}

export function announcementTitle(item: AnnouncementItem) {
  return (
    item.title?.trim() ||
    getPreviewText(item.content?.trim().split('\n')[0] ?? '', 80)
  )
}

export function mergeReceipts(first: Receipts, second: Receipts) {
  const merged = { ...first }
  for (const [key, incoming] of Object.entries(second)) {
    const current = merged[key]
    if (current?.read || incoming.read) merged[key] = { read: true }
    else if (current?.dismissed || incoming.dismissed) {
      merged[key] = { dismissed: true }
    } else {
      merged[key] = {
        snoozedUntil: Math.max(
          current?.snoozedUntil ?? 0,
          incoming.snoozedUntil ?? 0
        ),
      }
    }
  }
  return merged
}

// The API orders announcements by publish time. Filter before taking three,
// then retire overflow without marking it read in the timeline.
export function popupQueue(
  items: AnnouncementItem[],
  receipts: Receipts,
  now: number
) {
  const unread = items.filter((item) => {
    if (
      !item.readKey ||
      item.popupUntil == null ||
      (item.popupUntil !== 0 && item.popupUntil <= now)
    ) {
      return false
    }
    const receipt = receipts[item.readKey]
    return (
      !receipt?.read &&
      !receipt?.dismissed &&
      (receipt?.snoozedUntil ?? 0) <= now
    )
  })
  return {
    queue: unread.slice(0, popupLimit),
    overflow: unread.slice(popupLimit),
  }
}

// Read inside the browser lock so another tab or a partial refresh cannot
// offer the same entries twice. This marker never changes the unread count.
export function claimPopup(
  scope: string,
  items: AnnouncementItem[],
  receipts: Receipts,
  now: number
) {
  const marker = `${scope}:offered`
  const offered: Record<string, number> = {}
  const eligible = { ...receipts }
  try {
    const saved = JSON.parse(localStorage.getItem(marker) || '{}')
    for (const { readKey } of items) {
      if (
        readKey &&
        saved[readKey] > now &&
        saved[readKey] <= now + reminderDelay
      ) {
        offered[readKey] = saved[readKey]
        eligible[readKey] = { dismissed: true }
      }
    }
  } catch {
    // When storage is unavailable, the in-memory visit and tab lock still apply.
  }
  const batch = popupQueue(items, eligible, now)
  if (batch.queue.length) {
    for (const item of batch.queue) {
      offered[announcementKey(item)] = now + reminderDelay
    }
    try {
      localStorage.setItem(marker, JSON.stringify(offered))
    } catch {
      // Private browsing may disable persistence.
    }
  }
  return batch
}

// Keep authentication, checkout and account management uninterrupted.
const quietSections = new Set([
  'sign-in',
  'sign-up',
  'register',
  'otp',
  'forgot-password',
  'reset',
  'oauth',
  'user',
  'setup',
  'cn-restricted',
  'errors',
  'user-agreement',
  'privacy-policy',
  'profile',
  'wallet',
  'membership',
  'subscriptions',
  'invoices',
  'invoice-admin',
  'system-settings',
  'reseller',
  'reseller-application',
  'reseller-admin',
  'shop-admin',
])

export function popupRouteAllowed(path: string) {
  const [, section, page] = path.split('/')
  if (quietSections.has(section) || /^[45]\d{2}$/.test(section)) return false
  if (section === 'console' && page === 'topup') return false
  return section !== 'shop' || !['payment', 'checkout', 'orders'].includes(page)
}

import { useRouterState } from '@tanstack/react-router'
import {
  lazy,
  Suspense,
  useEffect,
  useEffectEvent,
  useRef,
  useState,
} from 'react'

import {
  useAnnouncementFeed,
  useAnnouncementSync,
} from '@/hooks/use-announcement-feed'
import {
  announcementKey,
  claimPopup,
  popupRouteAllowed,
} from '@/lib/announcements'
import { hasSessionHint } from '@/lib/session-hint'
import { useAuthStore } from '@/stores/auth-store'

const AnnouncementPopup = lazy(() => import('./announcement-popup'))

export function AnnouncementHost() {
  const feed = useAnnouncementFeed()
  useAnnouncementSync(feed)
  const path = useRouterState({ select: (s) => s.location.pathname })
  // The public boot path skips refresh for guests without a session hint.
  const authReady = useAuthStore(
    ({ auth }) =>
      !auth.pendingLoginVerification &&
      (auth.bootstrapState === 'complete' ||
        (auth.bootstrapState === 'idle' &&
          !auth.user &&
          !auth.session &&
          !hasSessionHint()))
  )
  const allowed = authReady && popupRouteAllowed(path)
  const attempted = useRef(false)
  const release = useRef<(() => void) | null>(null)
  const [batch, setBatch] = useState<{ scope: string; keys: string[] } | null>(
    null
  )

  // Snapshot once per visit. Background status refreshes update the bell only.
  const offer = useEffectEvent(() => {
    if (attempted.current || !allowed || !feed.ready || document.hidden) return
    attempted.current = true
    if (
      document.querySelector('[role="dialog"],[role="alertdialog"]') ||
      document.activeElement?.matches('input,textarea,[contenteditable="true"]')
    ) {
      return
    }
    const { queue, overflow } = claimPopup(
      feed.scope,
      feed.items,
      feed.receipts,
      Date.now()
    )
    if (!queue.length) return
    const keys = queue.map(announcementKey)
    feed.record(overflow, { dismissed: true })
    setBatch({ scope: feed.scope, keys })
    return new Promise<void>((resolve) => {
      release.current = resolve
    })
  })

  useEffect(() => {
    if (!allowed || !feed.ready || attempted.current) return
    let disposed = false
    const name = `${feed.scope}:popup`
    const start = () => {
      if (disposed || document.hidden || attempted.current) return
      if (navigator.locks) {
        void navigator.locks
          .request(name, { ifAvailable: true }, (lock) => {
            if (disposed) return
            if (lock) return offer()
            attempted.current = true
          })
          .catch(() => {
            if (!disposed) void offer()
          })
      } else {
        void offer()
      }
    }
    const timer = window.setTimeout(start, 180)
    document.addEventListener('visibilitychange', start)
    return () => {
      disposed = true
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', start)
    }
  }, [allowed, feed.ready, feed.scope])

  const keys = batch?.keys ?? []
  const queue = keys.flatMap((key) =>
    feed.items.filter((item) => item.readKey === key && item.popupUntil != null)
  )
  const visible =
    allowed &&
    batch?.scope === feed.scope &&
    queue.length > 0 &&
    queue.length === keys.length
  if (batch && !visible) setBatch(null)
  useEffect(() => {
    if (!visible) return
    return () => {
      release.current?.()
      release.current = null
    }
  }, [visible])
  if (!visible) return null

  return (
    <Suspense fallback={null}>
      <AnnouncementPopup
        queue={queue}
        items={feed.items}
        receipts={feed.receipts}
        record={feed.record}
        onDone={() => setBatch(null)}
      />
    </Suspense>
  )
}

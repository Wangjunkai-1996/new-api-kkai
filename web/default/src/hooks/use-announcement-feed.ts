import {
  skipToken,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { useCallback, useEffect, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import type { AnnouncementItem } from '@/components/announcement-entry'
import { useSiteConfig } from '@/features/site-config'
import { useStatus } from '@/hooks/use-status'
import {
  announcementKey,
  mergeReceipts,
  type Receipt,
  type Receipts,
} from '@/lib/announcements'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { getCurrentHost } from '@/lib/host-scope'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'
import { useNotificationStore } from '@/stores/notification-store'

const endpoint = '/api/user/announcement-receipts'
const empty: Receipts = {}
const guestKey = `announcements:${getCurrentHost()}:guest`

function storedReceipts(key: string): Receipts {
  try {
    const data = JSON.parse(localStorage.getItem(key) || '{}')
    return Object.fromEntries(
      Object.entries(data).filter(
        ([id, value]) =>
          /^(notice|id|legacy|hash):/.test(id) &&
          value &&
          typeof value === 'object'
      )
    ) as Receipts
  } catch {
    return {}
  }
}

function persist(key: string, receipts: Receipts) {
  try {
    if (Object.keys(receipts).length) {
      localStorage.setItem(key, JSON.stringify(receipts))
    } else localStorage.removeItem(key)
  } catch {
    // The in-memory query cache still works with storage disabled.
  }
}

type ReceiptResponse = { success: boolean; data: Receipts }

export function useAnnouncementFeed() {
  const client = useQueryClient()
  const userId = useAuthStore((s) => s.auth.user?.id)
  const { data: site } = useSiteConfig()
  const { status, loading, isPlaceholderData, error } = useStatus()
  const platform =
    site?.tenant_id === 0 && !site.maintenance && site.status === 'active'
  const enabled = platform && Boolean(status?.announcements_enabled)
  const announcements = status?.announcements
  const items = useMemo<AnnouncementItem[]>(
    () => (enabled && Array.isArray(announcements) ? announcements : []),
    [enabled, announcements]
  )
  const scope = userId
    ? `announcements:${getCurrentHost()}:${userId}`
    : guestKey
  const localKey = useMemo(() => ['announcement-local', scope], [scope])
  const remoteKey = useMemo(() => ['announcement-receipts', scope], [scope])
  const local =
    useQuery<Receipts>({
      queryKey: localKey,
      queryFn: skipToken,
      initialData: () => storedReceipts(scope),
    }).data ?? empty
  const sync = Boolean(
    userId && !isPlaceholderData && items.some((item) => item.readKey)
  )
  const remote = useQuery({
    queryKey: remoteKey,
    queryFn: async () =>
      requireServerSuccess(
        (await api.get<ReceiptResponse>(endpoint, { skipErrorHandler: true }))
          .data
      ).data,
    enabled: sync,
    retry: false,
    staleTime: 30_000,
    meta: { errorToast: false },
  })
  const legacy = useNotificationStore((s) => s.readAnnouncementKeys)
  const receipts = useMemo(() => {
    const merged = mergeReceipts(remote.data ?? empty, local)
    if (!userId || !sync) {
      for (const key of legacy) {
        if (key.startsWith('id:') || key.startsWith('hash:')) {
          merged[key] = { read: true }
        }
      }
    }
    return merged
  }, [legacy, local, remote.data, userId, sync])

  const record = useCallback(
    (selected: AnnouncementItem[], receipt: Receipt) => {
      if (!selected.length) return
      const changes = Object.fromEntries(
        selected.map((item) => [announcementKey(item), receipt])
      )
      client.setQueryData<Receipts>(localKey, (prev) => {
        const next = mergeReceipts(
          mergeReceipts(prev ?? empty, storedReceipts(scope)),
          changes
        )
        persist(scope, next)
        return next
      })
    },
    [client, localKey, scope]
  )

  return {
    items,
    scope,
    receipts,
    record,
    loading: loading || (sync && remote.isLoading),
    local,
    localKey,
    remoteKey,
    userId,
    remote: sync ? remote.data : undefined,
    ready:
      platform &&
      Boolean(status) &&
      !loading &&
      !isPlaceholderData &&
      !error &&
      (!sync || remote.isSuccess),
  }
}

// Mounted once in the root. Keep an account-specific outbox until the API
// confirms the write, so closing the page or losing connectivity is safe.
export function useAnnouncementSync(
  feed: ReturnType<typeof useAnnouncementFeed>
) {
  const { scope, localKey, remoteKey, local, remote, userId, items, ready } =
    feed
  const { t } = useTranslation()
  const client = useQueryClient()
  useEffect(() => {
    const receive = (event: StorageEvent) => {
      if (event.key !== scope) return
      client.setQueryData(localKey, storedReceipts(scope))
      if (userId && event.oldValue) {
        void client.invalidateQueries({ queryKey: remoteKey })
      }
    }
    window.addEventListener('storage', receive)
    return () => window.removeEventListener('storage', receive)
  }, [scope, localKey, remoteKey, client, userId])

  const { mutate, isPending, variables } = useMutation({
    mutationKey: remoteKey,
    mutationFn: async (changes: Receipts) =>
      requireServerSuccess(
        (
          await api.put<ReceiptResponse>(
            endpoint,
            { userId, changes },
            { skipErrorHandler: true }
          )
        ).data
      ).data,
    retry: 1,
    onError: (error) => {
      if (useAuthStore.getState().auth.user?.id !== userId) return
      handleServerError(error, undefined, {
        title: t(
          'Could not sync announcement history. We’ll retry on your next visit.'
        ),
      })
    },
    onSuccess: (data, changes) => {
      client.setQueryData<Receipts>(remoteKey, (prev) =>
        mergeReceipts(prev ?? empty, data)
      )
      // Only remove the acknowledged snapshot. A newer read in this or
      // another tab takes precedence over a pending snooze or dismissal.
      client.setQueryData<Receipts>(localKey, (prev) => {
        if (!prev) return prev
        const pending = mergeReceipts(prev, storedReceipts(scope))
        for (const [key, sent] of Object.entries(changes)) {
          const latest = pending[key]
          if (
            latest?.read === sent.read &&
            latest?.dismissed === sent.dismissed &&
            latest?.snoozedUntil === sent.snoozedUntil
          ) {
            delete pending[key]
          }
        }
        persist(scope, pending)
        return pending
      })
    },
  })

  useEffect(() => {
    if (!ready || !items.length || (userId && !remote)) return
    if (userId) {
      const guest =
        client.getQueryData<Receipts>(['announcement-local', guestKey]) ??
        storedReceipts(guestKey)
      if (Object.keys(guest).length) {
        const combined = mergeReceipts(local, guest)
        persist(scope, combined)
        client.setQueryData(localKey, combined)
        persist(guestKey, empty)
        client.setQueryData(['announcement-local', guestKey], empty)
        // When an existing local read already wins, no rerender is needed.
        if (client.getQueryData(localKey) !== local) return
      }
    }
    const keys = Object.keys(local)
    if (!keys.length) return
    const pending: Receipts = {}
    for (const item of items) {
      const key = announcementKey(item)
      const request = local[key]
      const current = remote?.[key]
      if (!request || current?.read) continue
      if (
        request.read ||
        (!current?.dismissed &&
          (request.dismissed ||
            (request.snoozedUntil ?? 0) > (current?.snoozedUntil ?? 0)))
      ) {
        pending[key] = request
      }
    }
    if (Object.keys(pending).length !== keys.length) {
      persist(scope, pending)
      client.setQueryData(localKey, pending)
      return
    }
    // Serialize writes. Failed snapshots stay on disk, without a render/retry loop.
    if (userId && !isPending && variables !== local) mutate(local)
  }, [
    client,
    items,
    local,
    localKey,
    mutate,
    remote,
    scope,
    userId,
    ready,
    isPending,
    variables,
  ])
}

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
import { useQuery } from '@tanstack/react-query'
import { useCallback, useEffect, type RefObject } from 'react'

import { api } from '@/lib/api'

export function isPlatformHome(content: string | null) {
  if (!content) return false
  try {
    if (!/^https?:\/\//i.test(content) && !content.startsWith('/assets/')) {
      return false
    }
    const url = new URL(content, window.location.origin)
    return (
      url.origin === window.location.origin &&
      url.pathname === '/assets/kikai-home.html' &&
      !url.username &&
      !url.password
    )
  } catch {
    return false
  }
}

export function useQualityPromotion(
  frame: RefObject<HTMLIFrameElement | null>,
  verifiedContent: string | null
) {
  const enabled = isPlatformHome(verifiedContent)
  const { data, isError, isFetchedAfterMount, refetch } = useQuery({
    queryKey: ['kkai', 'quality-promotion', enabled],
    enabled,
    queryFn: async ({ signal }) => {
      const response = await api.get<{
        success: boolean
        data?: { promotion_enabled?: boolean }
      }>('/api/quality/public', {
        signal,
        timeout: 4000,
        disableDuplicate: true,
        skipBusinessError: true,
        skipErrorHandler: true,
        skipAuthRefresh: true,
      })
      return (
        response.data.success === true &&
        response.data.data?.promotion_enabled === true
      )
    },
    refetchInterval: 60_000,
    refetchOnWindowFocus: 'always',
    refetchOnMount: 'always',
    gcTime: 0,
    retry: false,
    meta: { errorToast: false },
  })
  const allowed = enabled && !isError && isFetchedAfterMount && data === true
  const sync = useCallback(
    () => sendPromotion(frame, allowed),
    [frame, allowed]
  )

  useEffect(sync, [sync, verifiedContent])
  useEffect(() => {
    if (!enabled) return
    let active = true
    const onShow = (event: PageTransitionEvent) => {
      if (!event.persisted) return
      sendPromotion(frame, false)
      void refetch().then((result) => {
        if (active) {
          sendPromotion(frame, result.isSuccess && result.data === true)
        }
      })
    }
    window.addEventListener('pageshow', onShow)
    return () => {
      active = false
      window.removeEventListener('pageshow', onShow)
    }
  }, [enabled, frame, refetch, verifiedContent])
  return sync
}

function sendPromotion(
  frame: RefObject<HTMLIFrameElement | null>,
  allowed: boolean
) {
  const element = frame.current
  if (!element || !isPlatformHome(element.src)) return
  // The sandbox intentionally has an opaque origin. Only send a public flag.
  element.contentWindow?.postMessage(
    { type: 'kkai:quality', promotion_enabled: allowed },
    '*'
  )
}

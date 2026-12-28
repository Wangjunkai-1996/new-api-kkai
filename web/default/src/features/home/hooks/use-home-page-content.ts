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
import i18next from 'i18next'
import { useEffect, useState } from 'react'

import { isHttpUrl } from '@/lib/content-format'
import { handleServerError } from '@/lib/handle-server-error'
import { getCurrentHost } from '@/lib/host-scope'

import { getHomePageContent } from '../api'
import type { HomePageContentResult } from '../types'
import { isPlatformHome } from './use-quality-promotion'

const STORAGE_KEY = `home_page_content:${getCurrentHost()}`

/**
 * Hook to load and manage custom home page content
 * Supports both Markdown/HTML content and iframe URLs
 */
export function useHomePageContent(enabled = true): HomePageContentResult {
  const [content, setContent] = useState<string>('')
  const [isVerified, setIsVerified] = useState(false)
  const [isLoaded, setIsLoaded] = useState(false)

  useEffect(() => {
    if (!enabled) return
    let mounted = true

    const loadContent = async () => {
      setIsVerified(false)
      try {
        const cached = localStorage.getItem(STORAGE_KEY)
        if (cached && mounted) {
          setContent(cached)
        }
      } catch {
        // Browser storage is optional; the API remains authoritative.
      }

      try {
        const response = await getHomePageContent()
        const { success, data } = response

        if (!mounted) return

        const nextContent = success && data ? data : ''
        setContent(nextContent)
        setIsVerified(success === true)
        try {
          if (nextContent) {
            localStorage.setItem(STORAGE_KEY, nextContent)
          } else {
            localStorage.removeItem(STORAGE_KEY)
          }
        } catch {
          // A cache write failure must not turn a successful response into an error.
        }
      } catch (error) {
        if (!mounted) return
        handleServerError(error, i18next.t('Failed to load home page content'))
      } finally {
        if (mounted) {
          setIsLoaded(true)
        }
      }
    }

    loadContent()

    return () => {
      mounted = false
    }
  }, [enabled])

  const isUrl = isHttpUrl(content) || isPlatformHome(content)

  return { content, isLoaded, isVerified, isUrl }
}

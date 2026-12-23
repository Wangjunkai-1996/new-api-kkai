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
import { isAxiosError } from 'axios'
import { t } from 'i18next'
import { toast } from 'sonner'

import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

export const covers = [
  'clash',
  'account',
  'client',
  'troubleshoot',
  'prompt',
  'news',
] as const

export function coverURL(key: string) {
  const prefix = (import.meta.env.ASSET_PREFIX || '/').replace(/\/$/, '')
  const cover = covers.find((name) => name === key) ?? 'client'
  return `${prefix}/assets/academy/${cover}.svg`
}

export type Asset = { id: string; name: string; size: number; inline: boolean }
export type Topic = {
  id: string
  name: string
  intro: string
  prep?: string
  audience?: string
  level: string
  cover: string
}
type ArticleContent = {
  kind: 'guide' | 'news'
  title: string
  summary: string
  category: string
  series: string
  position: number
  cover: string
  tags: string
  highlights: string
  platforms: string
  verified: string
  source: string
  vendor: string
  note: string
  impact?: string
  actionAdvice?: string
  minutes: number
  files: Asset[]
}
export type Article = ArticleContent & {
  id: number
  revision?: number
  status: 'live' | 'draft' | 'offline' | 'trash'
  hasDraft?: boolean
  published?: ArticleContent
  date: number
  body?: string
}
export type Settings = {
  categories: Topic[]
  series: Topic[]
  picks: number[]
  revision: number
}
export type Catalog = Settings & { articles: Article[] }

export const adminPath = '/api/admin/academy'
export const publicPath = '/api/academy'
export const academyQuery = ['academy'] as const
export function useAcademy<T extends Catalog | Article>(
  admin: boolean,
  id?: number
) {
  const user = useAuthStore((s) => s.auth.user?.id)
  const path =
    (admin ? adminPath : publicPath) +
    (id === undefined ? '' : '/articles/' + id)
  return useQuery({
    queryKey: [...academyQuery, admin ? user : 0, path],
    queryFn: async ({ signal }): Promise<T> => {
      const res = await api.get(path, {
        signal,
        disableDuplicate: true,
        skipErrorHandler: true,
      })
      return requireServerSuccess(res.data).data
    },
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
  })
}

export function academyError(error: unknown) {
  const code = isAxiosError(error) ? error.response?.data?.code : undefined
  switch (code) {
    case 'ACADEMY_CONFLICT':
      return t('Content changed. Copy your edits before reloading.')
    case 'ACADEMY_IN_USE':
      return t('This category or collection is still in use.')
    case 'ACADEMY_INVALID':
      return t('Check the article fields, file format and size.')
    case 'ACADEMY_NOT_FOUND':
      return t('Article not found')
    default:
      return t('Request failed. Please try again.')
  }
}

export async function upload(file: File, inline: boolean): Promise<Asset> {
  const data = new FormData()
  data.append('file', file)
  const result = await api.post(
    `${adminPath}/files?inline=${inline ? '1' : '0'}`,
    data,
    { skipErrorHandler: true }
  )
  return requireServerSuccess(result.data).data
}

export async function download(file: Asset, id?: number) {
  try {
    const path = id === undefined ? adminPath : `${publicPath}/articles/${id}`
    const res = await api.get<Blob>(`${path}/files/${file.id}`, {
      responseType: 'blob',
      skipErrorHandler: true,
    })
    if (
      !(res.data instanceof Blob) ||
      res.data.type !== 'application/octet-stream'
    ) {
      throw new Error('Invalid attachment response')
    }
    const url = URL.createObjectURL(res.data)
    const link = document.createElement('a')
    link.href = url
    link.download = file.name
    link.click()
    window.setTimeout(() => URL.revokeObjectURL(url), 30000)
  } catch {
    toast.error(t('Download failed'))
  }
}

export function chapters(items: Article[], id: string) {
  return items
    .filter((item) => item.series === id)
    .sort((a, b) => a.position - b.position || a.id - b.id)
}
export function dateText(a: Article) {
  return a.verified || new Date(a.date * 1000).toLocaleDateString()
}
export function matches(a: ArticleContent, c: Catalog, query: string) {
  if (!query.trim()) return true
  return [
    a.title,
    a.summary,
    a.tags,
    a.platforms,
    a.vendor,
    c.categories.find((x) => x.id === a.category)?.name,
    c.series.find((x) => x.id === a.series)?.name,
  ]
    .join(' ')
    .toLowerCase()
    .includes(query.trim().toLowerCase())
}

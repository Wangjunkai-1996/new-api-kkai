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
import { fireEvent, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'

import { coverURL } from './api'
import { AcademySearch } from './common'
import { parseGuide } from './markdown'
import { GuideProse } from './prose'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))
vi.mock('@/lib/api', () => ({ api: {} }))

it('serves covers from the active frontend release and falls back to a known cover', () => {
  try {
    vi.stubEnv('ASSET_PREFIX', '/frontend-releases/test/default/')
    expect(coverURL('news')).toBe(
      '/frontend-releases/test/default/assets/academy/news.svg'
    )
    vi.stubEnv('ASSET_PREFIX', '/')
    expect(coverURL('../missing')).toBe('/assets/academy/client.svg')
  } finally {
    vi.unstubAllEnvs()
  }
})

it('selects the current search and leaves slash input alone while editing', () => {
  render(
    <>
      <AcademySearch admin value='Windows' change={vi.fn()} />
      <textarea aria-label='Markdown' />
    </>
  )
  const search = screen.getByRole<HTMLInputElement>('searchbox')
  const editor = screen.getByRole('textbox')
  editor.focus()
  fireEvent.keyDown(editor, { key: '/' })
  expect(editor).toHaveFocus()
  editor.blur()
  fireEvent.keyDown(window, { key: '/' })
  expect(search).toHaveFocus()
  fireEvent.keyDown(search, { key: 'Escape' })
  expect(search).not.toHaveFocus()
  search.setSelectionRange(0, 0)
  fireEvent.keyDown(window, { key: 'k', ctrlKey: true })
  expect(search).toHaveFocus()
  expect(search.selectionEnd).toBe(search.value.length)
})

it('keeps the contents, step headings, callouts and copyable code in sync', () => {
  const yaml = 'mode: rule\nport: 7890'
  const { blocks, headings } = parseGuide(
    [
      '## Before starting',
      '> [!TIP]\n> Back up the file',
      '### Change the port',
      `~~~yaml\n${yaml}\n~~~`,
      '> [!WARNING]\n> Check conflicts',
      '> [!CAUTION]\n> Keep the original',
      '## Before starting',
    ].join('\n\n')
  )
  const { container } = render(<GuideProse blocks={blocks} articleId={2} />)
  expect(headings.map((h) => h.title)).toEqual([
    'Before starting',
    'Change the port',
    'Before starting',
  ])
  expect(new Set(headings.map((h) => h.id)).size).toBe(3)
  for (const h of headings) {
    expect(container.querySelector(`#${h.id}`)).toHaveTextContent(h.title)
  }
  expect(screen.getAllByRole('complementary')).toHaveLength(3)
  expect(container.querySelector('code')?.textContent).toBe(yaml)
  expect(screen.getByRole('button', { name: 'Copy' })).toBeInTheDocument()
})

it('only embeds local screenshots and keeps unsafe links and HTML out of the reader', () => {
  const asset = 'a1111111-2222-4333-8444-555555555555'
  const { blocks } = parseGuide(
    [
      `![Setup](academy:${asset})`,
      '![Remote](https://example.org/ad.png)',
      '<iframe src="/private"></iframe>',
      '[bad](javascript:alert(1))',
      '[docs](https://example.org/docs)',
    ].join('\n\n')
  )
  const { container } = render(<GuideProse blocks={blocks} articleId={13} />)
  expect(screen.getAllByRole('img')).toHaveLength(1)
  expect(screen.getByAltText('Setup')).toHaveAttribute(
    'src',
    `/api/academy/articles/13/images/${asset}`
  )
  expect(container.querySelector('iframe')).toBeNull()
  expect(screen.getAllByRole('link')).toHaveLength(1)
  expect(screen.getByRole('link', { name: 'docs' })).toHaveAttribute(
    'href',
    'https://example.org/docs'
  )
})

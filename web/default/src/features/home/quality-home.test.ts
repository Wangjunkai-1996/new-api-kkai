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
import { readFileSync } from 'node:fs'

import { afterEach, expect, test, vi } from 'vitest'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('only a trusted parent flag reveals the keyboard demo without WebGL', () => {
  const html = readFileSync('public/assets/kikai-home.html', 'utf8')
  const page = new DOMParser().parseFromString(html, 'text/html')
  document.body.innerHTML = page.body.innerHTML
  const parent = document.body.appendChild(
    document.createElement('iframe')
  ).contentWindow
  if (!parent) throw new Error('Missing parent window')
  vi.stubGlobal('parent', parent)
  vi.stubGlobal('matchMedia', () => ({
    matches: true,
    addEventListener: vi.fn(),
  }))
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      observe() {}
      disconnect() {}
    }
  )
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
  const demo = [...page.scripts].find((node) =>
    node.textContent?.includes('function showGuaranteeExample()')
  )
  if (!demo) throw new Error('Missing guarantee demo')
  // Execute the trusted interactive script shipped with the sandboxed homepage.
  // eslint-disable-next-line no-eval
  window.eval(demo.textContent ?? '')
  const announce = (
    value: unknown,
    origin = location.origin,
    source = parent
  ) =>
    window.dispatchEvent(
      new MessageEvent('message', {
        source,
        origin,
        data: { type: 'kkai:quality', promotion_enabled: value },
      })
    )
  const root = document.documentElement
  announce('true')
  announce(true, 'https://other.invalid')
  announce(true, location.origin, window)
  expect(root).not.toHaveClass('quality-enabled')
  announce(true)
  expect(root).toHaveClass('quality-enabled')
  expect(document.querySelector('.gem canvas')).not.toHaveClass('ready')
  // The standalone home URL cannot serve arbitrary sibling assets at the edge.
  const fallback = readFileSync('public/assets/kikai-guardian-v3.png', 'base64')
  expect(document.querySelector('.gem img')).toHaveAttribute(
    'src',
    `data:image/png;base64,${fallback}`
  )
  const samples = document.querySelectorAll<HTMLButtonElement>('.sample')
  expect(samples).toHaveLength(6)
  samples[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'End' }))
  expect(document.activeElement).toBe(samples[5])
  expect(samples[5]).toHaveAttribute('aria-pressed', 'true')
  samples[5].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight' }))
  expect(document.activeElement).toBe(samples[0])
  expect(samples[0]).toHaveAttribute('aria-pressed', 'true')
  document.querySelector<HTMLButtonElement>('.settle')?.click()
  expect(document.querySelector('#net')).toHaveTextContent('$0.00')
  announce(false)
  expect(root).not.toHaveClass('quality-enabled')
})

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

import { fireEvent, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

const html = readFileSync('public/assets/kikai-home.html', 'utf8')
const writeText = vi.fn()
const execCommand = vi.fn()

beforeEach(() => {
  vi.useFakeTimers()
  writeText.mockReset()
  execCommand.mockReset()
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
  )
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
  Object.defineProperty(document, 'execCommand', {
    configurable: true,
    value: execCommand,
  })
  const page = new DOMParser().parseFromString(html, 'text/html')
  document.body.innerHTML = page.body.innerHTML
  // Execute only the trusted, checked-in page script to exercise its real buttons.
  // eslint-disable-next-line no-eval
  window.eval(page.querySelector('script')?.textContent ?? '')
})

afterEach(() => {
  vi.clearAllTimers()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  Reflect.deleteProperty(document, 'execCommand')
})

describe('custom home clipboard controls', () => {
  test('copies the exact example selected with the protocol keyboard controls', async () => {
    writeText.mockResolvedValue(undefined)
    const first = screen.getByRole('tab', { name: 'OpenAI Chat' })
    fireEvent.keyDown(first, { key: 'ArrowRight' })
    const responses = screen.getByRole('tab', {
      name: 'Responses',
      selected: true,
    })
    expect(responses).toHaveFocus()
    const example = screen.getByRole('tabpanel', { name: 'Responses' })
    expect(example).toHaveTextContent('/v1/responses')
    expect(example).toHaveTextContent('Content-Type: application/json')
    screen.getByRole('button', { name: '复制示例' }).click()
    await vi.waitFor(() =>
      expect(writeText).toHaveBeenCalledWith(example.textContent)
    )
    fireEvent.keyDown(responses, { key: 'Home' })
    fireEvent.keyDown(first, { key: 'ArrowLeft' })
    expect(screen.getByRole('tab', { name: 'Gemini Native' })).toHaveFocus()
  })

  test.each([
    ['copy-wechat-hero', 'duomimii_'],
    ['copy-wechat-ops', 'duomimii_'],
    ['copy-curl', 'https://api.kkai.win/v1/chat/completions'],
  ])(
    '%s copies through the fallback when iframe policy denies the API',
    async (id, content) => {
      writeText.mockRejectedValue(
        new DOMException('Blocked by policy', 'NotAllowedError')
      )
      execCommand.mockImplementation(() => {
        expect(document.querySelector('textarea')?.value).toContain(content)
        return true
      })
      const button = document.querySelector<HTMLButtonElement>(`#${id}`)
      if (!button) throw new Error(`Missing clipboard control: ${id}`)
      button.focus()
      button.click()

      await vi.waitFor(() => expect(button).toHaveTextContent('已复制'))
      expect(execCommand).toHaveBeenCalledWith('copy')
      expect(document.querySelector('textarea')).toBeNull()
      expect(document.activeElement).toBe(button)
    }
  )

  test('reports failure instead of success when both clipboard paths fail', async () => {
    writeText.mockRejectedValue(
      new DOMException('Blocked by policy', 'NotAllowedError')
    )
    execCommand.mockReturnValue(false)
    const button = screen.getByRole('button', { name: '复制微信：duomimii_' })
    button.click()

    await vi.waitFor(() =>
      expect(button).toHaveTextContent('复制失败，请手动复制：duomimii_')
    )
    expect(button).not.toHaveTextContent('已复制')
    expect(document.querySelector('textarea')).toBeNull()
  })

  test('uses the Clipboard API directly when permitted', async () => {
    writeText.mockResolvedValue(undefined)
    const button = screen.getByRole('button', { name: /^duomimii_/ })
    button.click()

    await vi.waitFor(() => expect(button).toHaveTextContent('已复制'))
    expect(writeText).toHaveBeenCalledWith('duomimii_')
    expect(execCommand).not.toHaveBeenCalled()
  })
})

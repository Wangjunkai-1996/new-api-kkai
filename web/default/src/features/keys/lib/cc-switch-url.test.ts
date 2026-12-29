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
import { afterEach, expect, test, vi } from 'vitest'

import { captureCCSwitchLaunch } from './cc-switch-test-utils'
import { buildCCSwitchURL, launchCCSwitch } from './cc-switch-url'

const apiKey = `sk-${'x'.repeat(48)}`
const codex = { model: 'gpt-6-astra' }
const claude = {
  model: 'claude-opus-5-5',
  haikuModel: 'claude-haiku-4-5',
  sonnetModel: 'claude-sonnet-4-6',
  opusModel: 'claude-opus-5-5',
}

afterEach(() => vi.unstubAllGlobals())

test.each([
  ['codex', 'GPT-稳定', codex],
  ['claude', 'claudecode-满血企业', claude],
  ['gemini', 'KKAI', { model: 'gemini-example' }],
] as const)(
  'keeps %s within the Windows protocol budget with balance queries',
  (app, name, models) => {
    const navigate = captureCCSwitchLaunch()
    const url = buildCCSwitchURL(app, name, models, apiKey, 'default')
    expect(url.length).toBeLessThanOrEqual(1800)
    expect(launchCCSwitch(url)).toBe('requested')
    expect(navigate).toHaveBeenCalledExactlyOnceWith(url)
    const params = new URL(url).searchParams
    expect(params.get('name')).toBe(name)
    expect(params.get('apiKey')).toBe(apiKey)
    expect(params.get('usageAutoInterval')).toBe('30')
    expect(atob(params.get('usageScript') ?? '')).not.toContain(apiKey)
    for (const [key, value] of Object.entries(models)) {
      expect(params.get(key)).toBe(value)
    }
  }
)

test.each([1800, 1801, 2000, 2001])(
  'applies the encoded length policy at %i characters',
  (length) => {
    const navigate = captureCCSwitchLaunch()
    const link = new URL(
      buildCCSwitchURL('codex', '中文', codex, apiKey, 'default')
    )
    const name = `中文${'x'.repeat(length - link.href.length)}`
    link.searchParams.set('name', name)
    expect(link.href).toHaveLength(length)
    expect(launchCCSwitch(link.href)).toBe(
      length > 2000 ? 'compatibility' : 'requested'
    )
    const params = new URL(navigate.mock.calls[0][0]).searchParams
    expect(params.has('usageScript')).toBe(length <= 2000)
    expect(params.has('homepage')).toBe(length <= 1800 || length > 2000)
    expect(params.get('config')).toBe(link.searchParams.get('config'))
    expect(params.get('name')).toBe(name)
    expect(params.get('apiKey')).toBe(apiKey)
  }
)

test('compatibility preserves the endpoint and all model mappings, removing only usage settings', () => {
  const navigate = captureCCSwitchLaunch()
  const url = buildCCSwitchURL('claude', 'KKAI', claude, apiKey)
  expect(launchCCSwitch(url, true)).toBe('compatibility')
  const result = new URL(navigate.mock.calls[0][0]).searchParams
  for (const [key, value] of new URL(url).searchParams) {
    expect(result.get(key)).toBe(key.startsWith('usage') ? null : value)
  }
})

test('does not navigate or truncate if even the minimal configuration is too long', () => {
  const navigate = captureCCSwitchLaunch()
  const url = buildCCSwitchURL('claude', '中文'.repeat(120), claude, apiKey)
  expect(launchCCSwitch(url)).toBe('too-long')
  expect(launchCCSwitch(url, true)).toBe('too-long')
  expect(navigate).not.toHaveBeenCalled()
})

test('handles a rejected navigation without exposing its URL', () => {
  const navigate = captureCCSwitchLaunch()
  navigate.mockImplementation(() => {
    throw new DOMException('blocked')
  })
  expect(launchCCSwitch(buildCCSwitchURL('codex', 'KKAI', codex, apiKey))).toBe(
    'blocked'
  )
})

// Evaluate only the local, static script that a client would decode.
const params = new URL(buildCCSwitchURL('codex', 'KKAI', codex, apiKey))
  .searchParams
const { extractor } = Function(
  `return ${atob(params.get('usageScript') ?? '')}`
)()
const wallet = {
  token_is_valid: true,
  unlimited_quota: true,
  token_total_available: 0,
  user_total_available: 500000,
  user_total_used: 1000000,
  user_total_granted: 1500000,
  quota_per_unit: 250000,
  usd_exchange_rate: 7,
  custom_currency_exchange_rate: 3,
  custom_currency_symbol: 'credits',
}
test.each([
  ['USD', 'USD', 2],
  ['CNY', 'CNY', 14],
  ['CUSTOM', 'credits', 6],
  ['TOKENS', 'TOKENS', 500000],
] as const)(
  'shows wallet amounts in %s for unlimited keys',
  (type, unit, remaining) => {
    expect(
      extractor({ code: true, data: { ...wallet, quota_display_type: type } })
    ).toEqual({
      isValid: true,
      planName: 'User Balance',
      unit,
      remaining,
      used: 2 * remaining,
      total: 3 * remaining,
    })
  }
)

test.each([
  [{ success: false, message: 'Denied' }, 'Denied'],
  [
    {
      data: {
        ...wallet,
        token_is_valid: false,
        token_invalid_reason: 'Expired',
      },
    },
    'Expired',
  ],
  [{ data: { ...wallet, user_total_available: 0 } }, 'User balance exhausted'],
  [
    { data: { token_is_valid: true, total_available: 123456 } },
    'Balance query unavailable',
  ],
] as const)(
  'never substitutes key credit for unavailable wallet data (%s)',
  (response, message) => {
    expect(extractor(response)).toEqual({
      isValid: false,
      invalidMessage: message,
    })
  }
)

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
import { toIntlLocale } from '@/i18n/languages'
import { getCurrencyDisplay } from '@/lib/currency'

import type { Amount } from './schema'

export function receiptDate(day: string, language?: string) {
  return new Intl.DateTimeFormat(toIntlLocale(language), {
    month: 'long',
    day: 'numeric',
    timeZone: 'Asia/Shanghai',
  }).format(new Date(day))
}

const formatter = new Intl.DateTimeFormat('sv-SE', {
  timeZone: 'Asia/Shanghai',
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hour12: false,
})
export function beijing(ms: number) {
  return Number.isFinite(ms) && ms > 0 ? formatter.format(ms) : '—'
}
export function amount(value: Amount | undefined, unknown: string) {
  if (value == null) return unknown
  if (
    typeof value === 'string' &&
    /^\d+$/.test(value) &&
    BigInt(value) > BigInt(Number.MAX_SAFE_INTEGER)
  ) {
    return `${value} quota`
  }
  const n = Number(value)
  if (!Number.isSafeInteger(n) || n < 0 || !/^\d+$/.test(String(value))) {
    return unknown
  }
  const { meta, config } = getCurrencyDisplay()
  if (meta.kind === 'tokens') return n.toLocaleString()
  const converted = (n / config.quotaPerUnit) * meta.exchangeRate
  if (!Number.isFinite(converted) || (n > 0 && converted < 0.0000005)) {
    return `${n} quota`
  }
  const options = { minimumFractionDigits: 2, maximumFractionDigits: 6 }
  if (meta.kind === 'custom') {
    return `${meta.symbol} ${converted.toLocaleString(undefined, options)}`
  }
  return converted.toLocaleString(undefined, {
    ...options,
    style: 'currency',
    currency: meta.currencyCode,
    currencyDisplay: 'narrowSymbol',
  })
}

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
import axios from 'axios'

import { beijing } from './format'
import { creditPageSchema, overviewSchema } from './schema'

export function receiptRetryAt(error: unknown, at: number) {
  if (!axios.isAxiosError(error) || error.response?.status !== 429) return 0
  const raw = String(error.response.headers?.['retry-after'] ?? '')
  const date = /^\d+$/.test(raw) ? at + Number(raw) * 1000 : Date.parse(raw)
  return Number.isFinite(date) ? date : at + 60000
}

export function parseReceiptResponse(
  path: string,
  value: unknown,
  params?: Record<string, string | number | undefined>
) {
  if (path === 'overview') {
    const data = overviewSchema.parse(value)
    if (
      data.receipt &&
      beijing(data.receipt.last_credited_at_ms).slice(0, 10) !==
        data.receipt.delivery_day
    ) {
      throw new Error('Invalid credit date')
    }
    return data
  }
  if (path !== 'credits') return value
  const result = creditPageSchema.parse(value)
  const { items, page_size, page, total } = result
  const destination = params?.destination
  const seen = new Set<string>()
  if (
    page !== (params?.p ?? 1) ||
    page_size !== (params?.page_size ?? 20) ||
    items.length !==
      Math.min(page_size, Math.max(0, total - (page - 1) * page_size)) ||
    new Set(items.map((item) => item.charge_id)).size !== items.length
  ) {
    throw new Error('Inconsistent credit page')
  }
  for (const item of items) {
    let sum = 0n
    for (const credit of item.credits) {
      if (
        seen.has(credit.credit_id) ||
        (destination && credit.destination !== destination) ||
        beijing(credit.credited_at_ms).slice(0, 10) !== item.delivery_day
      ) {
        throw new Error('Inconsistent allocation')
      }
      seen.add(credit.credit_id)
      sum += BigInt(credit.quota)
    }
    const refund = BigInt(item.refunded_quota)
    if (
      (typeof params?.from_day === 'string' &&
        item.delivery_day < params.from_day) ||
      (typeof params?.to_day === 'string' &&
        item.delivery_day > params.to_day) ||
      (params?.delivery_day && params.delivery_day !== item.delivery_day) ||
      beijing(item.sent_at_ms).slice(0, 10) !== item.day ||
      BigInt(item.charged_quota) > 2147483647n ||
      BigInt(item.charged_quota) - BigInt(item.other_refunded_quota) !==
        refund ||
      item.net_quota !== '0' ||
      (destination ? sum > refund : sum !== refund)
    ) {
      throw new Error('Inconsistent charge')
    }
  }
  return result
}

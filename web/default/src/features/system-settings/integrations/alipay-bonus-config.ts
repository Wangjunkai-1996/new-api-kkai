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
import * as z from 'zod'

import type { SystemOptionsResponse } from '../types'

export const ALIPAY_TOPUP_BONUS_OPTION = 'payment_setting.alipay_topup_bonus'

export const isAlipayBonusTierAmount = (value: string) =>
  /^[1-9][0-9]*$/.test(value) && Number.isSafeInteger(Number(value))

const bonusSchema = z
  .strictObject({
    enabled: z.boolean(),
    tiers_bps: z.record(
      z.string().refine(isAlipayBonusTierAmount),
      z.number().int().min(1).max(10_000)
    ),
  })
  .refine((value) => !value.enabled || Object.keys(value.tiers_bps).length > 0)

type BonusRow = { id: string; amount: string; percent: string }
export type AlipayBonusDraft = { enabled: boolean; rows: BonusRow[] }

export function getAlipayBonusOption(response?: SystemOptionsResponse) {
  if (response?.alipay_topup_bonus_supported !== true) return
  const option = response.data.find(
    (option) => option.key === ALIPAY_TOPUP_BONUS_OPTION
  )
  if (option) {
    return { raw: option.value, invalid: response.alipay_topup_bonus_invalid }
  }
}

export function parseAlipayBonusOption(raw?: string): AlipayBonusDraft | null {
  if (raw === undefined) return null
  try {
    const result = bonusSchema.safeParse(JSON.parse(raw))
    if (!result.success) return null
    return {
      enabled: result.data.enabled,
      rows: Object.entries(result.data.tiers_bps).map(([amount, bps]) => ({
        id: amount,
        amount,
        percent: String(bps / 100),
      })),
    }
  } catch {
    return null
  }
}

export function getMissingBonusTiers(
  savedDiscounts: string | undefined,
  existingRows: BonusRow[]
): Omit<BonusRow, 'id'>[] {
  if (!savedDiscounts) return []
  let discounts: unknown
  try {
    discounts = JSON.parse(savedDiscounts)
  } catch {
    return []
  }
  if (!discounts || typeof discounts !== 'object' || Array.isArray(discounts)) {
    return []
  }

  const entries = Object.entries(discounts)
  // The legacy setting is decoded as one numeric map by the backend.
  if (
    entries.some(
      ([amount, factor]) =>
        !/^[+-]?[0-9]+$/.test(amount) ||
        (factor !== null &&
          (typeof factor !== 'number' || !Number.isFinite(factor)))
    )
  ) {
    return []
  }
  const existingAmounts = new Set(existingRows.map((row) => row.amount))
  const rows: Omit<BonusRow, 'id'>[] = []
  for (const [amount, factor] of entries) {
    if (!isAlipayBonusTierAmount(amount) || existingAmounts.has(amount)) {
      continue
    }
    if (typeof factor !== 'number' || !(factor > 0 && factor < 1)) continue
    // Offset binary floating-point error at half a basis point.
    const bps = Math.round((1 - factor + Number.EPSILON) * 10_000)
    if (bps > 0) rows.push({ amount, percent: String(bps / 100) })
  }
  return rows.sort((a, b) => Number(a.amount) - Number(b.amount))
}

export function validateAlipayBonusDraft(draft: AlipayBonusDraft) {
  const firstRows = new Map<string, number>()
  const tiers: Record<string, number> = {}
  const errors: { amount?: string; percent?: string }[] = draft.rows.map(
    () => ({})
  )
  draft.rows.forEach(({ amount, percent }, index) => {
    if (!isAlipayBonusTierAmount(amount)) {
      errors[index].amount =
        'Enter a whole number from 1 to 9,007,199,254,740,991.'
    } else {
      const first = firstRows.get(amount)
      if (first === undefined) {
        firstRows.set(amount, index)
      } else {
        errors[first].amount = 'Base amounts must be unique.'
        errors[index].amount = 'Base amounts must be unique.'
      }
    }

    const parts = /^(0|[1-9][0-9]{0,2})(?:[.,]([0-9]{1,2}))?$/.exec(percent)
    const bps = parts
      ? Number(parts[1]) * 100 + Number((parts[2] ?? '').padEnd(2, '0'))
      : 0
    if (bps < 1 || bps > 10_000) {
      errors[index].percent =
        'Enter 0.01 to 100 with at most two decimal places.'
    } else if (!errors[index].amount) {
      tiers[amount] = bps
    }
  })

  const emptyEnabled = draft.enabled && draft.rows.length === 0
  const serialized = JSON.stringify({
    enabled: draft.enabled,
    tiers_bps: tiers,
  })
  const oversized = serialized.length > 16 * 1024
  return {
    emptyEnabled,
    errors,
    value:
      !emptyEnabled &&
      !oversized &&
      errors.every((error) => !error.amount && !error.percent)
        ? serialized
        : null,
  }
}

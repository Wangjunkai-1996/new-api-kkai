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

import { z } from 'zod'

import { cashoutPaidMinor } from './cashout-amount'

export const policySchema = z.object({
  rebateCashoutEnabled: z.boolean(),
  wechatCashoutEnabled: z.boolean(),
  alipayCashoutEnabled: z.boolean(),
  cashoutClaimEnabled: z.boolean(),
  separateApproval: z.boolean(),
  policyVersion: z
    .string()
    .regex(/^[1-9]\d*$/)
    .refine((value) => Number.isSafeInteger(Number(value))),
  noticeVersion: z.string(),
  notice: z.string(),
  minMinor: z.number().int().nonnegative(),
  maxMinor: z.number().int().nonnegative(),
  dailyMinor: z.number().int().nonnegative(),
  intervalSeconds: z.number().int().nonnegative(),
})
export const configuredPolicySchema = policySchema.extend({
  installedChannels: z.array(z.enum(['wechat', 'alipay'])).optional(),
})

function yuanInput(minor: number) {
  const digits = String(minor).padStart(3, '0')
  return digits.slice(0, -2) + (minor % 100 ? '.' + digits.slice(-2) : '')
}

const amount = z
  .string()
  .transform((value) => cashoutPaidMinor(value) ?? 0)
  .pipe(z.number().positive())

function nextNoticeVersion(version: string, policyVersion: string) {
  if (!version) return 'v1'
  if (/^v[0-9]{1,62}$/.test(version)) {
    return `v${BigInt(version.slice(1)) + 1n}`
  }
  return `v${BigInt(policyVersion) + 1n}`
}

export function cashoutPolicyForm(
  policy: z.infer<typeof configuredPolicySchema>,
  defaultNotice: string
) {
  const firstSetup =
    policy.policyVersion === '1' &&
    !policy.rebateCashoutEnabled &&
    !policy.cashoutClaimEnabled &&
    !policy.wechatCashoutEnabled &&
    !policy.alipayCashoutEnabled &&
    !policy.minMinor &&
    !policy.maxMinor &&
    !policy.dailyMinor &&
    !policy.intervalSeconds &&
    !policy.notice &&
    !policy.noticeVersion
  const channels = policy.installedChannels ?? []
  const defaults = {
    rebateCashoutEnabled: policy.rebateCashoutEnabled,
    cashoutClaimEnabled: policy.cashoutClaimEnabled,
    wechatCashoutEnabled: firstSetup
      ? channels.includes('wechat')
      : policy.wechatCashoutEnabled,
    alipayCashoutEnabled: firstSetup
      ? channels.includes('alipay')
      : policy.alipayCashoutEnabled,
    separateApproval: firstSetup ? false : policy.separateApproval,
    minimum: firstSetup ? '20' : yuanInput(policy.minMinor),
    maximum: firstSetup ? '2000' : yuanInput(policy.maxMinor),
    daily: firstSetup ? '2000' : yuanInput(policy.dailyMinor),
    hours: firstSetup
      ? '24'
      : String(Number((policy.intervalSeconds / 3600).toFixed(6))),
    notice: policy.notice || defaultNotice,
  }

  const schema = policySchema
    .pick({
      rebateCashoutEnabled: true,
      cashoutClaimEnabled: true,
      wechatCashoutEnabled: true,
      alipayCashoutEnabled: true,
      separateApproval: true,
    })
    .extend({
      minimum: amount,
      maximum: amount,
      daily: amount,
      hours: z
        .string()
        .transform((value) => {
          // Preserve exact seconds on edits to unrelated fields in legacy policies.
          if (!firstSetup && value === defaults.hours) {
            return policy.intervalSeconds
          }
          if (!/^\d{1,13}(?:\.\d{1,2})?$/.test(value)) return -1
          const [whole, fraction = ''] = value.split('.')
          return Number(whole) * 3600 + Number(fraction.padEnd(2, '0')) * 36
        })
        .pipe(z.number().int().nonnegative()),
      notice: z
        .string()
        .refine(
          (value) =>
            value.trim().length > 0 &&
            new TextEncoder().encode(value).length <= 8000
        ),
    })
    .refine((v) => v.maximum >= v.minimum, { path: ['maximum'] })
    .refine((v) => v.daily >= v.maximum, { path: ['daily'] })
    .transform(({ minimum, maximum, daily, hours, notice, ...switches }) => ({
      ...switches,
      expectedVersion: Number(policy.policyVersion),
      minMinor: minimum,
      maxMinor: maximum,
      dailyMinor: daily,
      intervalSeconds: hours,
      notice,
      noticeVersion:
        policy.noticeVersion && notice === policy.notice
          ? policy.noticeVersion
          : nextNoticeVersion(policy.noticeVersion, policy.policyVersion),
    }))
  return { defaults, schema, firstSetup }
}

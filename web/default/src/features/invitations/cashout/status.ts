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

import { formatInvitationDate } from '../format'
import {
  CashoutError,
  type CashoutDetail,
  type CashoutChannel,
  type CashoutStatus,
} from './api'

export const cashoutStatusLabels = {
  pending_review: 'Awaiting Review',
  awaiting_payment: 'Awaiting Payment',
  paying: 'Payment in Progress',
  reconciling: 'Awaiting Reconciliation',
  paid: 'Paid',
  withdrawn: 'Withdrawn',
  rejected: 'Rejected',
  closed_unpaid: 'Closed Without Payment',
} as const satisfies Record<CashoutStatus, string>

export const cashoutChannelLabels = {
  wechat: 'WeChat Pay',
  alipay: 'Alipay',
} as const satisfies Record<CashoutChannel, string>

export function formatCashoutAmount(minor: number, language?: string) {
  return new Intl.NumberFormat(toIntlLocale(language), {
    style: 'currency',
    currency: 'CNY',
    minimumFractionDigits: 2,
  }).format(minor / 100)
}

export function formatCashoutTime(time?: string | null) {
  if (!time) return '-'
  const offset = time.endsWith('Z') ? '+00:00' : time.slice(-6)
  const isoLocal = time.replace(/(?:Z|[+-]\d{2}:\d{2})$/, 'Z')
  const date = new Date(isoLocal)
  if (!Number.isFinite(date.getTime())) return formatInvitationDate(time)
  const text = new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'short',
    timeZone: 'UTC',
  }).format(date)
  return `${text} (UTC${offset})`
}

const errorLabels = {
  PREVIEW_REQUIRED: 'Refresh the payment preview and confirm again.',
  NOTICE_VERSION_REQUIRED:
    'Update the notice version when changing its contents.',
  CHANNEL_UNAVAILABLE: 'No cashout channel is currently available.',
  VERIFY_REQUIRED: 'Verify your identity again before continuing.',
  FORBIDDEN: 'This cashout action is unavailable.',
  NOT_FOUND: 'This cashout action is unavailable.',
  STALE_VERSION: 'The cashout changed. Reload it before continuing.',
  QUOTE_CHANGED:
    'The cashout quote changed. Review the new amount before continuing.',
  DUPLICATE_TRANSACTION:
    'This transaction has already been recorded. Reconcile the original payment.',
  REFUND_PAUSED: 'Cashout paused for a related refund.',
  INVALID_IMAGE: 'Choose a readable PNG or JPEG image.',
  EVIDENCE_REQUIRED: 'Complete the required payment evidence.',
  LIMIT_REACHED: 'The cashout limit has been reached.',
  IDENTITY_NOT_AVAILABLE: 'Cashout is unavailable for this account.',
  NO_ELIGIBLE_RECORDS: 'No rebates are eligible for cashout.',
  LIMIT_EXCEEDED: 'The entire batch exceeds the cashout limit.',
  REQUEST_INTERVAL: 'The cashout waiting period has not ended.',
  NO_ELIGIBLE_REBATES: 'No rebates are eligible for cashout.',
  BELOW_MINIMUM: 'The eligible rebates are below the cashout minimum.',
  ABOVE_MAXIMUM: 'The entire batch exceeds the cashout limit.',
  OPEN_CASHOUT: 'You already have a cashout in progress.',
  IN_PROGRESS: 'You already have a cashout in progress.',
  NO_CHANNEL: 'No cashout channel is currently available.',
  COOLDOWN: 'The cashout waiting period has not ended.',
  IDEMPOTENCY_CONFLICT:
    'Check the original cashout operation before continuing.',
} as const

export function cashoutReasonLabel(code?: string) {
  return code && Object.hasOwn(errorLabels, code)
    ? errorLabels[code as keyof typeof errorLabels]
    : undefined
}

export function cashoutErrorLabel(error: unknown) {
  if (error instanceof CashoutError) {
    return (
      cashoutReasonLabel(error.code) ??
      ([401, 403, 404].includes(error.status)
        ? 'This cashout action is unavailable.'
        : undefined) ??
      (error.status === 409
        ? 'The cashout changed. Reload it before continuing.'
        : undefined) ??
      ([413, 415].includes(error.status)
        ? 'Choose a readable PNG or JPEG image.'
        : undefined) ??
      'The cashout request could not be completed.'
    )
  }
  return 'The cashout request could not be completed.'
}

export const accountLabel = (account: CashoutDetail['account']) =>
  typeof account === 'string'
    ? account
    : account?.label || account?.name || account?.id || account?.accountId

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
import { Link } from '@tanstack/react-router'
import { ShieldCheck } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'

import { amount } from './format'
import { useLabels, useMainAccount } from './hooks'
import { useAmountsHidden } from './receipt-preferences'
import type { QualityReference } from './schema'

export function ReceiptLink() {
  const { t } = useTranslation()
  const platform = useMainAccount()
  const visible = useIsSidebarModuleVisible('/usage-logs/common')
  if (!platform || !visible) return null
  return (
    <Link
      className='text-primary inline-flex items-center gap-1 text-xs font-medium hover:underline'
      to='/usage-logs'
      search={{ quality: 'statements' }}
    >
      <ShieldCheck aria-hidden='true' className='size-4' />
      {t('GPT refunds')}
    </Link>
  )
}

export function ChargeReference({
  receipt,
  onOpen,
}: {
  receipt: QualityReference
  onOpen?: () => void
}) {
  const { t } = useTranslation()
  const label = useLabels()
  const hidden = useAmountsHidden()
  const platform = useMainAccount()
  if (!platform) return null
  if (!receipt.charge_id) {
    return (
      <span className='block text-xs'>
        {t('GPT protection')} · {t('Under review')}
      </span>
    )
  }
  return (
    <Link
      className='text-primary block text-xs hover:underline'
      from='/usage-logs/$section'
      to='/usage-logs/$section'
      params={{ section: 'common' }}
      search={(prev) => ({ ...prev, charge_id: receipt.charge_id })}
      onClick={(event) => {
        event.stopPropagation()
        onOpen?.()
      }}
    >
      {t('GPT protection')} · {label(receipt.state)}
      {receipt.state === 'credited' &&
        (hidden
          ? ' ••••'
          : ` ${amount(receipt.refunded_quota, t('Under review'))}`)}
    </Link>
  )
}

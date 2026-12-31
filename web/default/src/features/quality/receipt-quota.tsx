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
import { useTranslation } from 'react-i18next'

import { amount } from './format'
import { useAmountsHidden } from './receipt-preferences'
import type { Amount } from './schema'

export function Quota({
  value,
  positive = false,
}: {
  value?: Amount
  positive?: boolean
}) {
  const { t } = useTranslation()
  const hidden = useAmountsHidden()
  if (hidden) return <bdi aria-label={t('Amount hidden')}>••••</bdi>
  const display = amount(value, t('Under review'))
  const credit =
    positive && value != null && /^[0-9]*[1-9][0-9]*$/.test(String(value))
  return (
    <bdi
      className='font-semibold tabular-nums'
      title={value != null ? `${String(value)} quota` : undefined}
    >
      {credit && '+'}
      {display}
    </bdi>
  )
}

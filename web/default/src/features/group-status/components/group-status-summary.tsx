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

import { beijing } from '@/features/quality/format'

import type { GroupStatusResult } from '../types'

export function GroupStatusSummary(props: {
  result?: GroupStatusResult
  isError: boolean
}) {
  const { t } = useTranslation()
  const result = props.result
  let source = t('Live sampling')
  if (!result) source = props.isError ? t('Loading failed') : t('Loading...')
  else if (result.data_source === 'none') source = t('Awaiting traffic')
  else if (!result.redis_available) source = t('Fallback mode · local sampling')
  else if (result.data_source.startsWith('database')) {
    source = t('Database + live sampling')
  }

  const updated = beijing((result?.generated_at ?? 0) * 1000)
  return (
    <p className='gs-snapshot'>
      <strong title={result?.data_source}>{source}</strong>
      {result && result.generated_at > 0 && (
        <>
          <span aria-hidden='true'>·</span>
          <time
            dateTime={new Date(result.generated_at * 1000).toISOString()}
            title={updated}
          >
            {t('Updated {{time}}', { time: updated.slice(-8) })} ·{' '}
            {t('Beijing time')}
          </time>
        </>
      )}
    </p>
  )
}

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

import { GROUP_SIGNAL_COUNT } from '../signal'
import type { GroupRecentEvent } from '../types'

const slots = Array.from({ length: GROUP_SIGNAL_COUNT }, (_, slot) => slot)

export function GroupSignalBars(props: {
  requests: { key: string; label: string; status: GroupRecentEvent['status'] }[]
  summary: string
  onSelect: (key: string) => void
}) {
  const { t } = useTranslation()
  return (
    <>
      <div className='gs-trace-heading'>
        <span>{t('Last 60 requests')}</span>
        <span>{t('Older → newer')}</span>
      </div>
      {props.requests.length ? (
        <div className='gs-trace' role='img' aria-label={props.summary}>
          {slots.map((slot) => {
            const request =
              props.requests[slot - GROUP_SIGNAL_COUNT + props.requests.length]
            if (!request) return <i key={slot} aria-hidden='true' />
            // The detail slider is the single keyboard entry for the same events.
            return (
              <button
                type='button'
                key={slot}
                tabIndex={-1}
                title={request.label}
                data-result={request.status}
                onClick={() => props.onSelect(request.key)}
              />
            )
          })}
        </div>
      ) : (
        <p className='gs-empty-trace'>{t('No history data available')}</p>
      )}
    </>
  )
}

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

import type { GroupDirectoryRow } from '../directory'
import type { GroupStatusWindow } from '../types'
import { GroupStatusCard } from './group-status-card'

export function GroupStatusList(props: {
  rows: readonly GroupDirectoryRow[]
  window: GroupStatusWindow
  expanded: string | null
  onExpand: (group: string | null) => void
}) {
  const { t } = useTranslation()
  return (
    <>
      <div className='gs-grid'>
        {props.rows.map((row) => (
          <GroupStatusCard
            key={row.group.group}
            row={row}
            window={props.window}
            expanded={props.expanded === row.group.group}
            onExpandedChange={(open) =>
              props.onExpand(open ? row.group.group : null)
            }
          />
        ))}
      </div>
      <footer className='gs-footer'>
        <div
          className='gs-legend'
          role='group'
          aria-label={t('Request history legend')}
        >
          <span>
            <i className='gs-success-mark' />
            {t('Success')}
          </span>
          <span>
            <i className='gs-failure-mark' />
            {t('Failed')}
          </span>
          <span>
            <i className='gs-empty-mark' />
            {t('No records')}
          </span>
        </div>
      </footer>
    </>
  )
}

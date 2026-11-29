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

import { ChevronLeft, ChevronRight } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import type { GroupStatusEntry, GroupStatusWindow } from '../types'
import { GroupStatusCard } from './group-status-card'

export const GROUPS_PER_PAGE = 12

export function GroupStatusList(props: {
  groups: GroupStatusEntry[]
  window: GroupStatusWindow
  page: number
  total: number
  expanded: string | null
  onExpand: (group: string | null) => void
  onPage: (page: number) => void
}) {
  const { t } = useTranslation()
  const offset = (props.page - 1) * GROUPS_PER_PAGE
  return (
    <>
      <div className='gs-grid'>
        {props.groups.map((group) => (
          <GroupStatusCard
            key={group.group}
            group={group}
            window={props.window}
            expanded={props.expanded === group.group}
            onExpandedChange={(open) =>
              props.onExpand(open ? group.group : null)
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
        <div className='gs-pages'>
          <span aria-live='polite'>
            {t('{{start}}–{{end}} of {{total}}', {
              start: offset + 1,
              end: offset + props.groups.length,
              total: props.total,
            })}
          </span>
          <Button
            variant='outline'
            size='icon-xs'
            aria-label={t('Previous page')}
            disabled={props.page === 1}
            onClick={() => props.onPage(props.page - 1)}
          >
            <ChevronLeft />
          </Button>
          <Button
            variant='outline'
            size='icon-xs'
            aria-label={t('Next page')}
            disabled={offset + props.groups.length >= props.total}
            onClick={() => props.onPage(props.page + 1)}
          >
            <ChevronRight />
          </Button>
        </div>
      </footer>
    </>
  )
}

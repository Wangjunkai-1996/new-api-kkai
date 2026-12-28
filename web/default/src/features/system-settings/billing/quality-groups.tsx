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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useQualityIdentity } from '@/features/quality/api'
import { beijing } from '@/features/quality/format'
import { GroupQualityBadge } from '@/features/quality/group-quality'

import type { AdminGroup, QualityAction } from './quality-admin'
import { QualityConfirm } from './quality-confirm'

export function QualityGroupControls(props: { group: AdminGroup }) {
  const identity = useQualityIdentity()
  return <GroupControls key={identity} {...props} />
}

function GroupControls(props: { group: AdminGroup }) {
  const { t } = useTranslation()
  const [target, setTarget] = useState<QualityAction>()
  const group = props.group
  const reasons: Record<string, string> = {
    MISSING_CHARGE_COVERAGE: t('Missing charge coverage'),
    MISSING_EVIDENCE: t('Incomplete evidence'),
    UNCLASSIFIED_MODEL: t('Unclassified model'),
  }
  return (
    <div className='grid min-w-0 gap-1 text-xs'>
      <div className='flex flex-wrap items-center gap-2'>
        <GroupQualityBadge quality={group} checked />
        <span className='text-muted-foreground'>
          v{group.policy_version} · {beijing(group.effective_at_ms)}
        </span>
      </div>
      <span className='wrap-anywhere'>
        {t('Covered models')} · {(group.covered_models ?? []).join(', ') || '—'}
      </span>
      {group.blocked_reason && (
        <span className='text-amber-800 dark:text-amber-300'>
          {reasons[group.blocked_reason] ?? group.blocked_reason}
        </span>
      )}
      {group.mode === 'closing' && (
        <p>{t('Coverage continues until recovery for any open incident.')}</p>
      )}
      <div className='flex flex-wrap items-center gap-2'>
        {group.mode === 'off' && (
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => setTarget({ kind: 'simulate', group })}
          >
            {t('Run simulation')}
          </Button>
        )}
        {group.mode === 'covered' && (
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => setTarget({ kind: 'disable', group })}
          >
            {t('Disable coverage')}
          </Button>
        )}
        <Link
          to='/system-settings/billing/$section'
          params={{ section: 'quality' }}
          className='text-primary underline underline-offset-4'
        >
          {t('Daily quality settlement')}
        </Link>
      </div>
      {target && (
        <QualityConfirm target={target} close={() => setTarget(undefined)} />
      )}
    </div>
  )
}

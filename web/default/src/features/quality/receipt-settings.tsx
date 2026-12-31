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
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { Switch } from '@/components/ui/switch'
import { useIsSidebarModuleVisible } from '@/hooks/use-sidebar-config'

import { useReceiptPreferences } from './receipt-preferences'

export function ReceiptSettings() {
  const { t } = useTranslation()
  const heading = useRef<HTMLHeadingElement>(null)
  const logs = useIsSidebarModuleVisible('/usage-logs/common')
  const { systemReduced, reduceMotion, setLessMotion } = useReceiptPreferences()
  useEffect(() => {
    if (location.hash === '#refund-notifications') {
      heading.current?.focus({ preventScroll: true })
      heading.current?.scrollIntoView?.({ block: 'center' })
    }
  }, [])
  return (
    <section className='space-y-2 border-b pb-4 text-sm'>
      <h3
        ref={heading}
        tabIndex={-1}
        id='refund-notifications'
        className='scroll-mt-24 font-semibold'
      >
        {t('GPT refund notifications')}
      </h3>
      <p className='text-muted-foreground'>
        {t(
          'We group credits by the day they arrive. Additional credits update the receipt and mark it unread again.'
        )}
      </p>
      {logs && (
        <Link
          to='/usage-logs'
          search={{ quality: 'notifications' }}
          className='text-primary inline-block'
        >
          {t('GPT refunds')}
        </Link>
      )}
      <div className='flex items-center justify-between gap-4'>
        <label htmlFor='refund-motion'>
          {t('Reduce refund animations on this device')}
        </label>
        <Switch
          id='refund-motion'
          checked={reduceMotion}
          disabled={systemReduced}
          onCheckedChange={setLessMotion}
        />
      </div>
      {systemReduced && (
        <p className='text-muted-foreground text-xs'>
          {t('Reduced motion is enabled by your system.')}
        </p>
      )}
    </section>
  )
}

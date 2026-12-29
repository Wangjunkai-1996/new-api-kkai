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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import type { CCSwitchLaunchResult } from '../../lib/cc-switch-url'

interface Props {
  result: CCSwitchLaunchResult
  endpoint: string
  onCompatibility: () => void
  onCopy: () => void
  disabled: boolean
}

export function CCSwitchLaunchFeedback(props: Props) {
  const { t } = useTranslation()
  const [showManual, setShowManual] = useState(false)
  const manualOnly = props.result === 'too-long'

  return (
    <div className='bg-muted/50 space-y-3 rounded-lg p-3 text-sm'>
      <div role='status' className='space-y-1'>
        {manualOnly ? (
          <p>
            {t('The import link is too long. Configure CC Switch manually.')}
          </p>
        ) : (
          <>
            <p className='font-medium'>
              {props.result === 'blocked'
                ? t('The browser could not open CC Switch.')
                : t('Open request sent. Confirm the import in CC Switch.')}
            </p>
            <p className='text-muted-foreground'>
              {props.result === 'compatibility'
                ? t('Compatibility mode skips balance queries.')
                : t(
                    'If nothing happens, start CC Switch or try importing without balance queries.'
                  )}
            </p>
          </>
        )}
      </div>
      {!manualOnly && (
        <div className='flex flex-wrap items-center gap-2'>
          {props.result !== 'compatibility' && (
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={props.disabled}
              onClick={props.onCompatibility}
            >
              {t('Import in compatibility mode')}
            </Button>
          )}
          <Button
            type='button'
            size='sm'
            variant='link'
            aria-expanded={showManual}
            onClick={() => setShowManual(!showManual)}
          >
            {t('Manual setup')}
          </Button>
        </div>
      )}
      {(manualOnly || showManual) && (
        <div className='space-y-2'>
          <p>{t('API endpoint')}</p>
          <code className='bg-background block rounded p-2 text-xs break-all select-all'>
            {props.endpoint}
          </code>
          <Button
            type='button'
            size='sm'
            variant='outline'
            onClick={props.onCopy}
          >
            {t('Copy API key')}
          </Button>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Keep your API key private. Do not share it or include it in screenshots.'
            )}
          </p>
        </div>
      )}
    </div>
  )
}

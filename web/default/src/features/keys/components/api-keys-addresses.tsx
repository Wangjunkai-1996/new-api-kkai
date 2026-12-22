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

import { CopyButton } from '@/components/copy-button'
import { LoadingState } from '@/components/loading-state'
import { useApiInfo } from '@/features/dashboard/hooks/use-status-data'
import { useStatus } from '@/hooks/use-status'
import { getBgColorClass } from '@/lib/colors'
import { getConfiguredApiAddress, publicApiAddress } from '@/lib/host-scope'

export function ApiKeysAddresses() {
  const [protocol, setProtocol] = useState<'openai' | 'claude'>()
  const [line, setLine] = useState('')
  const { t } = useTranslation()
  const { status, loading } = useStatus()
  const { items } = useApiInfo()
  const serverAddress = getConfiguredApiAddress(status)
  const addresses = items.length
    ? items
    : [
        {
          url: serverAddress || publicApiAddress(window.location.origin),
          route: serverAddress ? t('Default API address') : t('Current domain'),
          description: '',
          color: 'blue',
        },
      ]

  const active = addresses.find((item) => item.url === line) ?? addresses[0]
  const mode = protocol ?? (/\/v1\/?$/.test(active.url) ? 'openai' : 'claude')
  return (
    <section className='keys-endpoint' aria-label={t('API Addresses')}>
      <strong>{t('API endpoint')}</strong>
      {loading ? (
        <LoadingState inline size='sm' message={t('Loading...')} />
      ) : (
        <>
          <div
            className='keys-lines flex flex-nowrap overflow-x-auto'
            role='list'
            aria-label={t('API Addresses')}
          >
            {addresses.map((address) => {
              let url = address.url
              const root = url.replace(/\/v1\/?$/, '').replace(/\/+$/, '')
              if (protocol === 'openai') url = `${root}/v1`
              if (protocol === 'claude') url = root
              const chosen = active === address
              const route = (
                <>
                  <span
                    className={`size-1.5 rounded-full ${getBgColorClass(address.color)}`}
                  />
                  {address.route}
                  {address.description && (
                    <span className='sr-only'>{address.description}</span>
                  )}
                </>
              )
              return (
                <div key={address.url} role='listitem' data-active={chosen}>
                  {addresses.length === 1 ? (
                    <span className='keys-line' title={address.description}>
                      {route}
                    </span>
                  ) : (
                    <button
                      type='button'
                      className='keys-line'
                      aria-pressed={chosen}
                      title={address.description}
                      onClick={() => setLine(address.url)}
                    >
                      {route}
                    </button>
                  )}
                  <div className='keys-url'>
                    <code className='break-all'>{url}</code>
                    <CopyButton
                      value={url}
                      variant='outline'
                      size='sm'
                      tooltip={t('Copy API URL')}
                      successChildren={t('Copied')}
                      aria-label={`${t('Copy API URL')}: ${url}`}
                    >
                      {t('Copy')}
                    </CopyButton>
                  </div>
                </div>
              )
            })}
          </div>
          <div className='keys-seg'>
            <button
              type='button'
              aria-pressed={mode === 'openai'}
              onClick={() => setProtocol('openai')}
            >
              OpenAI (/v1)
            </button>
            <button
              type='button'
              aria-pressed={mode === 'claude'}
              onClick={() => setProtocol('claude')}
            >
              {t('Claude root URL')}
            </button>
          </div>
        </>
      )}
    </section>
  )
}

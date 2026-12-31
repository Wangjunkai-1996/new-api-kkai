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
import axios from 'axios'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { receiptRetryAt } from './receipt-response'

export function ReceiptQueryError({
  error,
  retry,
}: {
  error: unknown
  retry: () => void
}) {
  const { t } = useTranslation()
  const status = axios.isAxiosError(error) ? error.response?.status : undefined
  const [released, setReleased] = useState<unknown>(null)
  const blocked = status === 429 && error !== released
  let message = t('This record is unavailable.')
  if (status === 409) {
    message = t('Your refund receipt has changed. Check the latest version.')
  }
  if (status === 429) message = t('Please try again later.')
  useEffect(() => {
    if (!blocked) return
    const now = Date.now()
    const timer = setTimeout(
      () => setReleased(error),
      Math.max(0, receiptRetryAt(error, now) - now)
    )
    return () => clearTimeout(timer)
  }, [error, blocked])
  return (
    <div
      role='alert'
      className='flex flex-wrap items-center justify-between gap-2 p-3 text-sm'
    >
      {message}
      {status !== 401 && status !== 403 && (
        <Button variant='outline' size='sm' disabled={blocked} onClick={retry}>
          {status === 409 ? t('Refresh') : t('Retry')}
        </Button>
      )}
    </div>
  )
}

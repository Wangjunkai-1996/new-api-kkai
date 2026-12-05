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
import { Copy } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useCopyToClipboard } from '@/hooks/use-copy-to-clipboard'

export function ImageRequestId(props: { value: string }) {
  const { t } = useTranslation()
  const { copyToClipboard } = useCopyToClipboard({
    successMessage: t('Request ID copied.'),
  })
  return (
    <span className='inline-flex max-w-full min-w-0 items-center gap-1'>
      <span className='break-all'>{props.value}</span>
      <Button
        type='button'
        size='icon-sm'
        variant='ghost'
        aria-label={t('Copy request ID')}
        title={t('Copy request ID')}
        onClick={() => void copyToClipboard(props.value)}
      >
        <Copy aria-hidden='true' />
      </Button>
    </span>
  )
}

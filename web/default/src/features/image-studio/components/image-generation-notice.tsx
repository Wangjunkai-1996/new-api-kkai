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

import { toIntlLocale } from '@/i18n/languages'

import { isImageGenerationCheckingOutcome } from '../image-domain'
import { getImageGenerationErrorKey } from '../image-generation-error'
import type { ImageGeneration } from '../types'

export function ImageGenerationNotice({
  generation,
}: {
  generation: ImageGeneration
}) {
  const { t, i18n } = useTranslation()
  const checking = isImageGenerationCheckingOutcome(generation)
  const uncertain = checking || generation.status === 'unknown'
  const errorKey = getImageGenerationErrorKey(generation)
  let cause: string | undefined
  if (uncertain) {
    switch (generation.error_code) {
      case 'image_rate_limited':
        cause = t('The image service rate-limited this request.')
        break
      case 'image_service_unavailable':
        cause = t('The image service is temporarily unavailable.')
        break
      case 'image_request_timeout':
        cause = t('The image request timed out.')
        break
      case 'image_result_unavailable':
        cause = t(
          'The image results could not be delivered. Please contact support.'
        )
        break
    }
  }
  let message = errorKey ? t(errorKey) : undefined
  if (checking) {
    message = cause
      ? t(
          'We are checking for saved images. You can leave and check your library later.'
        )
      : t(
          'This request returned an unclear result. The system is checking for saved output. Please do not submit it again.'
        )
  } else if (
    generation.status === 'unknown' &&
    (generation.billing_outcome === 'refunded' ||
      generation.billing_outcome === 'no_charge')
  ) {
    message = t(
      'The result could not be confirmed. Contact support with the request ID if you need help.'
    )
  }
  const terminal = generation.status !== 'submitting'
  return (
    <>
      {cause && <span className='block'>{cause}</span>}
      {message && <span className='block'>{message}</span>}
      {checking && !!generation.recovery_deadline_at && (
        <span className='block'>
          {t('Scheduled result check · {{time}}', {
            time: new Date(
              generation.recovery_deadline_at * 1000
            ).toLocaleString(toIntlLocale(i18n.language), {
              hour: '2-digit',
              minute: '2-digit',
              month: 'short',
              day: 'numeric',
            }),
          })}
        </span>
      )}
      {terminal && generation.billing_outcome === 'refunded' && (
        <span className='block'>
          {t('Your reserved quota has been refunded.')}
        </span>
      )}
      {terminal && generation.billing_outcome === 'no_charge' && (
        <span className='block'>{t('There is no charge for this task.')}</span>
      )}
    </>
  )
}

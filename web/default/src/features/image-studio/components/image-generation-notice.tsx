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
import {
  IMAGE_CONTENT_POLICY_ERROR_KEY,
  getImageErrorAction,
  getImageErrorReason,
  getImageGenerationErrorKey,
  getImageSupportHint,
} from '../image-generation-error'
import type { ImageGeneration } from '../types'

export function ImageGenerationNotice({
  generation,
  showSupport,
}: {
  generation: ImageGeneration
  showSupport?: boolean
}) {
  const { t, i18n } = useTranslation()
  const checking = isImageGenerationCheckingOutcome(generation)
  const uncertain = checking || generation.status === 'unknown'
  const errorKey = getImageGenerationErrorKey(generation)
  const policyWarning = errorKey === IMAGE_CONTENT_POLICY_ERROR_KEY
  const reason =
    !policyWarning && (uncertain || generation.status === 'failed')
      ? getImageErrorReason(t, generation.image_error)
      : undefined
  let cause = uncertain ? reason : undefined
  if (uncertain && !cause) {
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
    message = t(
      'We are checking whether any images were saved. Wait before generating again and check this task in your library.'
    )
  } else if (reason && generation.status === 'failed') {
    message = reason
  }
  const action =
    reason && !uncertain
      ? getImageErrorAction(t, generation.image_error)
      : undefined
  const terminal = generation.status !== 'submitting'
  return (
    <>
      {policyWarning && (
        <strong className='block font-medium'>
          {t('Content safety warning')}
        </strong>
      )}
      {message && <span className='block'>{message}</span>}
      {action && <span className='block'>{action}</span>}
      {cause && <span className='block'>{cause}</span>}
      {showSupport &&
        !checking &&
        (generation.status === 'unknown' ||
          generation.status === 'failed' ||
          generation.status === 'archive_failed') && (
          <span className='block'>
            {getImageSupportHint(t, generation.request_id)}
          </span>
        )}
      {checking && !!generation.recovery_deadline_at && (
        <span className='block'>
          {t('Result check deadline · {{time}}', {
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

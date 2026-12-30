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
import type { TFunction } from 'i18next'

import type { ImageErrorDescription } from './schemas'
import type { ImageGeneration } from './types'

export const IMAGE_CONTENT_POLICY_ERROR_KEY =
  'This image request was blocked because it did not pass the content safety review. Review and revise your prompt or reference images before submitting it again. If you submit violating content again or try to bypass the review, your platform account may be suspended.'

export function imageFormatLabel(format: string): string {
  if (format === 'jpeg') return 'JPG'
  if (format === 'webp') return 'WebP'
  return format.toUpperCase()
}

export function getImageErrorReason(
  t: TFunction,
  error?: ImageErrorDescription
): string | undefined {
  switch (error?.reason) {
    case 'chat_endpoint_unsupported':
      return t('This image model cannot be used in chat mode.')
    case 'edit_mask_unsupported':
      return t('This model cannot change only the part you selected.')
    case 'generation_image_field_unsupported':
      return t('Text-to-image does not use a reference picture.')
    case 'edit_style_unsupported':
      return t(
        'This image edit includes a style setting that the service does not support.'
      )
    case 'response_format_b64_only':
      return t(
        'The image service cannot return pictures in the way your tool requested.'
      )
    case 'image_local_file_required':
      return t(
        'Your description refers to files on your device, which the image service cannot open.'
      )
    case 'image_text_only':
      return t('The image service returned text, but no picture.')
    case 'image_result_missing':
      return t(
        'The image service could not provide a picture for this request.'
      )
    case 'image_upstream_quota_exhausted':
      return t('The image service cannot generate pictures right now.')
    case 'upstream_outcome_unknown':
      return t('The result of this image request could not be confirmed.')
    case 'image_request_timeout':
      return t('The image service did not respond in time.')
    case 'unknown':
      return t('We could not identify the problem with this image request.')
    case 'reference_format_unsupported': {
      const index = error.params?.reference_index
      if (error.params?.detected) {
        const format = imageFormatLabel(error.params.detected)
        return index
          ? t(
              'Reference image {{index}} uses a file format this service cannot open ({{format}}).',
              { index, format }
            )
          : t(
              'A reference image uses a file format this service cannot open ({{format}}).',
              {
                format,
              }
            )
      }
      return index
        ? t(
            'Reference image {{index}} uses a file format this service cannot open.',
            { index }
          )
        : t('A reference image uses a file format this service cannot open.')
    }
    case 'reference_mime_mismatch': {
      const index = error.params?.reference_index
      const declared = error.params?.declared
      const detected = error.params?.detected
      if (declared && detected) {
        const formats = {
          declared: imageFormatLabel(declared),
          detected: imageFormatLabel(detected),
        }
        return index
          ? t(
              'Reference image {{index}} is marked as {{declared}}, but the file is actually {{detected}}.',
              { index, ...formats }
            )
          : t(
              'A reference image is marked as {{declared}}, but the file is actually {{detected}}.',
              formats
            )
      }
      return index
        ? t(
            'The format of reference image {{index}} does not match its file.',
            { index }
          )
        : t('The format of a reference image does not match its file.')
    }
  }
}

export function getImageErrorAction(
  t: TFunction,
  error?: ImageErrorDescription
): string | undefined {
  switch (error?.reason) {
    case 'chat_endpoint_unsupported':
      return t(
        'Switch to image generation mode in your tool. If you cannot find that option, use Image Studio.'
      )
    case 'edit_mask_unsupported':
      return t(
        'Upload only the original image and describe what you want to change. To edit only the selected area, use a tool that supports local edits.'
      )
    case 'generation_image_field_unsupported':
      return t(
        'Remove the reference picture to create one from text. To edit the picture, switch to {{editMode}} and upload it again.',
        { editMode: t('imageStudio.mode.edit') }
      )
    case 'edit_style_unsupported':
      return t(
        'If the tool you used lets you turn off the style setting, do so and try again. If you cannot find it, send this message and the Request ID to that tool’s support team.'
      )
    case 'response_format_b64_only':
      return t(
        'Send this message and the Request ID to the support team for the tool you used.'
      )
    case 'image_local_file_required':
      return t(
        'Describe the picture directly or upload a reference image in {{editMode}} mode.',
        { editMode: t('imageStudio.mode.edit') }
      )
    case 'image_text_only':
      return t(
        'Keep the request ID and contact support so they can check why no picture was returned.'
      )
    case 'image_result_missing':
      return t('Check the original task before trying again.')
    case 'image_upstream_quota_exhausted':
      return t(
        'Please try again later. If this keeps happening, contact support.'
      )
    case 'upstream_outcome_unknown':
      return t(
        'Check this task in your library later. Contact support with the request ID if it still has no result.'
      )
    case 'image_request_timeout':
      return t(
        'Check the original task first. Contact support if it still has no result.'
      )
    case 'unknown':
      return t('Keep the request ID and contact support before trying again.')
    case 'reference_format_unsupported':
    case 'reference_mime_mismatch':
      return t(
        'Open the image in an editor, export it as a single-frame JPG or PNG, and replace the original reference.'
      )
  }
}

export function getImageSupportHint(t: TFunction, requestId?: string): string {
  return requestId
    ? t('Give support the number shown under Request ID.')
    : t(
        'Tell support the approximate submission time and the model you selected.'
      )
}

export function getImageSubmissionError(
  t: TFunction,
  code: unknown
): string | undefined {
  switch (code) {
    case 'insufficient_user_quota':
      return t('Your account quota is insufficient. Top up and try again.')
    case 'image_prompt_too_long':
      return t('imageStudio.validation.promptTooLong')
    case 'invalid_image_size':
      return t('imageStudio.validation.customSizeInvalid')
    case 'image_asset_too_large':
      return t('imageStudio.referenceTooLarge')
    case 'invalid_image_asset':
      return t('imageStudio.referenceProcessingFailed')
    case 'image_token_limit_reached':
      return t('imageStudio.token.limitReached')
    case 'image_token_group_unavailable':
      return t('imageStudio.token.groupUnavailable')
    case 'image_token_models_unavailable':
      return t('imageStudio.token.modelsUnavailable')
  }
}

export function getImageGenerationErrorKey(
  generation: Pick<ImageGeneration, 'status' | 'error_code'>
): string | null {
  if (generation.status === 'unknown') {
    return 'The generation result could not be confirmed. Please contact support before submitting again.'
  }
  if (generation.status === 'submitting' || generation.status === 'succeeded') {
    return null
  }
  if (generation.status === 'partial') {
    return [
      'image_result_unavailable',
      'partial_archive',
      'archive_failed',
    ].includes(generation.error_code?.trim().toLowerCase() ?? '')
      ? 'Some generated images could not be saved. Please contact support.'
      : 'Only some requested images are available. You can view the completed images.'
  }

  switch (generation.error_code?.trim().toLowerCase()) {
    case 'upstream_content_policy':
    case 'content_policy':
    case 'content_policy_violation':
    case 'prompt_blocked':
      return IMAGE_CONTENT_POLICY_ERROR_KEY
    case 'image_service_unavailable':
      return 'Image generation is temporarily unavailable. Try another model or try again later.'
    case 'image_rate_limited':
      return 'The image service rate-limited this request. No image was delivered.'
    case 'image_request_timeout':
    case 'image_queue_expired':
      return 'Image generation timed out. Please try again later.'
    case 'image_invalid_request':
      return 'The image settings are not supported. Adjust the settings and try again.'
    case 'image_reference_invalid':
      return 'The reference image could not be processed. Replace it and try again.'
    case 'image_result_unavailable':
    case 'partial_archive':
    case 'archive_failed':
      return 'The image results could not be delivered. Please contact support.'
    case 'insufficient_user_quota':
      return 'Your account quota is insufficient. Top up and try again.'
    case 'image_partial_result':
      return 'Only some requested images are available. You can view the completed images.'
    case 'image_prepare_failed':
    case 'image_generation_failed':
      return 'Image generation could not be completed. Please try again later or contact support.'
    default:
      if (generation.status === 'archive_failed') {
        return 'The image results could not be delivered. Please contact support.'
      }
      return 'This creation did not finish. Contact support to check what happened.'
  }
}

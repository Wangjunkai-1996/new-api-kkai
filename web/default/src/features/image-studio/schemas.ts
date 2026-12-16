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
import { z } from 'zod'

import { IMAGE_STUDIO_MAX_REFERENCE_IMAGES } from './image-edit-domain'
import { IMAGE_REFERENCE_DEFAULT_MAX_BYTES } from './image-reference-metadata'

export const imageSizeConstraintsSchema = z
  .object({
    max_edge: z.number().int().positive(),
    step: z.number().int().positive(),
    min_pixels: z.number().int().positive(),
    max_pixels: z.number().int().positive(),
    max_aspect_ratio: z.number().finite().positive(),
  })
  .superRefine((value, context) => {
    if (value.min_pixels > value.max_pixels) {
      context.addIssue({
        code: 'custom',
        path: ['min_pixels'],
        message: 'imageStudio.validation.customSizeInvalid',
      })
    }
    if (value.step > value.max_edge) {
      context.addIssue({
        code: 'custom',
        path: ['step'],
        message: 'imageStudio.validation.customSizeInvalid',
      })
    }
  })

const imageMediaUrlSchema = z.string().refine((value) => {
  if (value.startsWith('/') && !value.startsWith('//')) return true
  try {
    const url = new URL(value)
    return url.protocol === 'https:' || url.protocol === 'http:'
  } catch {
    return false
  }
}, 'imageStudio.validation.mediaUrlInvalid')

export const imageParameterValueSchema = z.union([
  z.string(),
  z.number().finite(),
  z.boolean(),
])

export const imageParametersSchema = z.record(
  z.string(),
  imageParameterValueSchema
)

const imageParameterBaseSchema = z.object({
  key: z.string().min(1).max(64),
  label: z.string().min(1).max(128),
  request_key: z.string().min(1).max(64),
  required: z.boolean().optional(),
})

export const imageParameterSchema = z.discriminatedUnion('control', [
  imageParameterBaseSchema.extend({
    control: z.literal('select'),
    options: z
      .array(z.object({ label: z.string().min(1), value: z.string().min(1) }))
      .min(1),
  }),
  imageParameterBaseSchema.extend({
    control: z.literal('integer'),
    min: z.number().int(),
    max: z.number().int(),
  }),
  imageParameterBaseSchema.extend({ control: z.literal('boolean') }),
])

export const imageModelProfileSchema = z.object({
  id: z.number().int().positive(),
  model: z.string().min(1),
  display_name: z.string().min(1),
  description: z.string(),
  provider_label: z.string(),
  specification_version: z.number().int().positive(),
  specification: z.object({
    version: z.number().int().positive(),
    max_reference_images: z
      .number()
      .int()
      .min(0)
      .max(IMAGE_STUDIO_MAX_REFERENCE_IMAGES)
      .optional(),
    custom_size: imageSizeConstraintsSchema.optional(),
    parameters: z.array(imageParameterSchema),
  }),
  default_parameters: imageParametersSchema,
  effective_max_outputs: z.number().int().min(1).max(4).default(1),
  has_published_sample: z.boolean().optional(),
  enabled: z.boolean(),
  sort_order: z.number().int(),
  created_at: z.number().int(),
  updated_at: z.number().int(),
})

export const imageAssetSchema = z.object({
  id: z.number().int().positive(),
  position: z.number().int().default(0),
  state: z.enum(['staging', 'ready', 'failed', 'deleted']),
  thumbnail_state: z.enum(['pending', 'ready', 'failed']),
  mime_type: z.string(),
  size_bytes: z.number().int().nonnegative(),
  width: z.number().int().nonnegative(),
  height: z.number().int().nonnegative(),
  failure_reason: z.string().optional(),
  content_url: imageMediaUrlSchema.optional(),
  thumbnail_url: imageMediaUrlSchema.optional(),
  download_url: imageMediaUrlSchema.optional(),
})

export const imageSampleSchema = z.object({
  id: z.number().int().positive(),
  model_profile_id: z.number().int().positive(),
  image_asset_id: z.number().int().positive(),
  model: z.string().min(1),
  title: z.string().min(1),
  prompt: z.string().min(1),
  model_version: z.number().int().positive(),
  parameters: imageParametersSchema,
  category: z.string().min(1),
  status: z.enum(['draft', 'published']),
  sort_order: z.number().int(),
  asset: imageAssetSchema,
  created_at: z.number().int(),
  updated_at: z.number().int(),
})

const supportedFormats = z.enum(['png', 'jpeg', 'webp'])
const unsupportedFormats = z.enum(['gif', 'bmp', 'tiff', 'avif', 'heif', 'ico'])
const referencePosition = z
  .number()
  .int()
  .min(1)
  .max(IMAGE_STUDIO_MAX_REFERENCE_IMAGES)
const referenceParams = z.strictObject({
  reference_index: referencePosition.optional(),
})
export const imageErrorSchema = z.discriminatedUnion('reason', [
  z.strictObject({
    reason: z.enum([
      'chat_endpoint_unsupported',
      'edit_style_unsupported',
      'edit_mask_unsupported',
      'response_format_b64_only',
      'generation_image_field_unsupported',
      'image_local_file_required',
      'image_text_only',
      'image_result_missing',
      'image_upstream_quota_exhausted',
      'upstream_outcome_unknown',
      'image_request_timeout',
      'unknown',
    ]),
    params: z.strictObject({}).optional(),
  }),
  z.strictObject({
    reason: z.literal('reference_format_unsupported'),
    params: referenceParams
      .extend({ detected: unsupportedFormats.optional() })
      .optional(),
  }),
  z.strictObject({
    reason: z.literal('reference_mime_mismatch'),
    params: referenceParams
      .extend({
        declared: z.union([supportedFormats, unsupportedFormats]).optional(),
        detected: supportedFormats.optional(),
      })
      .refine(
        (params) => !params.declared || params.declared !== params.detected
      )
      .optional(),
  }),
])

export type ImageErrorDescription = z.infer<typeof imageErrorSchema>

// A bad optional description must never hide an otherwise readable task.
const optionalImageError = imageErrorSchema.optional().catch(undefined)

export const imageSubmitFailureSchema = z.object({
  success: z.literal(false),
  code: z.literal('image_generation_failed'),
  data: z.null().optional(),
  image_error: optionalImageError,
  request_id: z
    .string()
    .regex(/^[A-Za-z0-9._:-]{1,128}$/)
    .optional()
    .catch(undefined),
})

export const imageGenerationSchema = z.object({
  id: z.number().int().positive(),
  model_profile_id: z.number().int().positive(),
  sample_id: z.number().int().positive().optional(),
  specification_version: z.number().int().positive(),
  model: z.string().min(1),
  prompt: z.string(),
  parameters: imageParametersSchema,
  request_id: z.string(),
  status: z.enum([
    'submitting',
    'succeeded',
    'partial',
    'failed',
    'archive_failed',
    'unknown',
  ]),
  execution_state: z.string().optional(),
  recovery_deadline_at: z.number().int().nonnegative().optional(),
  billing_outcome: z.string().optional(),
  requested_count: z.number().int().nonnegative(),
  succeeded_count: z.number().int().nonnegative(),
  final_quota: z.number().int().nonnegative(),
  failure_stage: z.string().optional(),
  error_code: z.string().optional(),
  error_message: z.string().optional(),
  image_error: optionalImageError,
  started_at: z.number().int(),
  finished_at: z.number().int(),
  created_at: z.number().int(),
  assets: z.array(imageAssetSchema),
})

export const imageGenerationInputSchema = z
  .object({
    generation_id: z.number().int().positive(),
    mode: z.enum(['generation', 'edit', 'unknown']),
    references_available: z.boolean(),
    references: z
      .array(
        z.object({
          id: z.number().int().positive(),
          sha256: z.string().regex(/^[a-f0-9]{64}$/),
          size_bytes: z.number().int().positive(),
          mime_type: z.string(),
          width: z.number().int().nonnegative(),
          height: z.number().int().nonnegative(),
          content_url: imageMediaUrlSchema.optional(),
        })
      )
      .max(IMAGE_STUDIO_MAX_REFERENCE_IMAGES),
  })
  .superRefine((input, context) => {
    const ids = input.references.map((reference) => reference.id)
    if (
      new Set(ids).size !== ids.length ||
      (input.mode === 'generation' && ids.length > 0) ||
      (input.mode === 'edit' && input.references_available && ids.length === 0)
    ) {
      context.addIssue({
        code: 'custom',
        path: ['references'],
        message: 'Invalid generation references',
      })
    }
  })

const imageTokenCapabilityFields = {
  required_group: z.string().min(1),
  has_usable_token: z.boolean(),
  can_create: z.boolean(),
  effective_models: z.array(z.string()),
  async_submission_enabled: z.boolean().optional(),
  async_models: z.array(z.string()).optional(),
  max_reference_bytes: z
    .number()
    .int()
    .positive()
    .default(IMAGE_REFERENCE_DEFAULT_MAX_BYTES),
  max_reference_total_bytes: z
    .number()
    .int()
    .positive()
    .default(IMAGE_REFERENCE_DEFAULT_MAX_BYTES),
  status: z.enum([
    'ready',
    'missing',
    'group_unavailable',
    'limit_reached',
    'models_unavailable',
  ]),
  token: z
    .object({
      id: z.number().int().positive(),
      name: z.string(),
      group: z.string(),
    })
    .optional(),
}

const validateImageTokenCapability = (
  value: z.infer<z.ZodObject<typeof imageTokenCapabilityFields>>,
  context: z.RefinementCtx
): void => {
  if (
    value.status === 'ready' &&
    (!value.has_usable_token ||
      !value.token ||
      value.token.group !== value.required_group)
  ) {
    context.addIssue({
      code: 'custom',
      path: ['token'],
      message: 'imageStudio.validation.tokenInvalid',
    })
  }
}

export const imageTokenCapabilitySchema = z
  .object(imageTokenCapabilityFields)
  .superRefine(validateImageTokenCapability)

export const imageTokenCreateResultSchema = z
  .object({ ...imageTokenCapabilityFields, created: z.boolean() })
  .superRefine(validateImageTokenCapability)

export const imageQuoteSchema = z.object({
  quota: z.number().int().nonnegative(),
  display_amount: z.string(),
  quote_token: z.string().min(1).max(8192),
  expires_at: z.number().int().positive(),
  other_ratios: z.record(z.string(), z.number()).optional(),
})

export const imageComposerSchema = z.object({
  model_profile_id: z
    .number()
    .int()
    .positive('imageStudio.validation.modelRequired'),
  prompt: z
    .string()
    .trim()
    .min(1, 'imageStudio.validation.promptRequired')
    .max(8000, 'imageStudio.validation.promptTooLong'),
  parameters: imageParametersSchema,
  sample_id: z.number().int().positive().optional(),
})

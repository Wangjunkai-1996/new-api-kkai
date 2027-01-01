import { z } from 'zod'

import { parseYuan } from '@/features/wallet/lib/campaign'

export const schema = z
  .object({
    enabled: z.boolean(),
    name: z.string().trim().min(1).max(32),
    starts_at: z.number().int().positive().max(253402300799),
    ends_at: z.number().int().positive().max(253402300799),
    rate_bps: z.number().int().min(1).max(9999),
    min_minor: z.number().int().min(100).max(99999999),
    presets: z.array(z.number().int().min(100).max(99999999)).min(1).max(16),
    methods: z.array(z.string().min(1)).min(1).max(16),
  })
  .refine(
    (v) =>
      v.starts_at < v.ends_at &&
      v.presets.every(
        (n, i) => n >= v.min_minor && (!i || v.presets[i - 1] < n)
      )
  )

export function beijingTime(seconds: number) {
  return new Date((seconds + 28800) * 1000).toISOString().slice(0, 16)
}

export type Draft = {
  name: string
  start: string
  end: string
  rate: string
  minimum: string
  presets: string
  methods: string[]
  enabled: boolean
}

export function campaignSettings(values: Partial<Draft>) {
  return schema.safeParse({
    name: values.name,
    enabled: values.enabled,
    methods: values.methods,
    starts_at: Date.parse(`${values.start}:00+08:00`) / 1000,
    ends_at: Date.parse(`${values.end}:00+08:00`) / 1000,
    rate_bps: parseYuan(values.rate ?? ''),
    min_minor: parseYuan(values.minimum ?? ''),
    presets: values.presets?.split(/[,，]/).map((value) => parseYuan(value)),
  }).data
}

import { z } from 'zod'

export const campaignPreset = z.object({
  paid_minor: z.number().int().positive(),
  credit: z.object({
    amount: z.string().regex(/^\d+(?:\.\d+)?$/),
    unit: z.enum(['USD', 'TOKENS']),
  }),
})

const activeCampaign = z.object({
  status: z.literal('active'),
  starts_at: z.number().int(),
  ends_at: z.number().int(),
  server_time: z.number().int(),
  name: z.string().min(1),
  version: z.string().min(1),
  methods: z.array(z.string().min(1)).min(1),
  min_minor: z.number().int().min(100),
  max_minor: z.number().int().min(100),
  rate_bps: z.number().int().min(1).max(9999),
  unit_price: z.string(),
  regular_unit: z.string(),
  presets: z.array(campaignPreset).min(1),
})

export const campaignInfo = z.discriminatedUnion('status', [
  activeCampaign,
  z.object({
    status: z.literal('scheduled'),
    server_time: z.number().int(),
    starts_at: z.number().int(),
  }),
  z.object({
    status: z.literal('unavailable'),
    methods: z.array(z.string()).optional(),
  }),
])
export type CampaignInfo = z.infer<typeof campaignInfo>
export type ActiveCampaign = z.infer<typeof activeCampaign>

export function parseYuan(value: string): number | null {
  const input = value.trim()
  if (!/^\d+(?:\.\d{0,2})?$/.test(input)) return null
  const [whole, fraction = ''] = input.split('.')
  const minor = Number(whole) * 100 + Number(fraction.padEnd(2, '0'))
  return Number.isSafeInteger(minor) ? minor : null
}

export function formatYuan(minor: number | string, compact = false) {
  const digits = String(minor).padStart(3, '0')
  const tail = digits.slice(-2)
  const yuan = digits.slice(0, -2).replaceAll(/\B(?=(\d{3})+(?!\d))/g, ',')
  return `¥${yuan}${compact && tail === '00' ? '' : `.${tail}`}`
}

export function campaignCredit(amount: string, locale: string | undefined) {
  const format = new Intl.NumberFormat(locale, { maximumFractionDigits: 4 })
  const decimalFormat = format.format as (amount: string | number) => string
  const rounded = decimalFormat(amount)
  return (amount.split('.')[1]?.length ?? 0) > 4 ? `≈ ${rounded}` : rounded
}

export function campaignDate(seconds: number, locale: string | undefined) {
  return new Intl.DateTimeFormat(locale, {
    timeZone: 'Asia/Shanghai',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  }).format(seconds * 1000)
}

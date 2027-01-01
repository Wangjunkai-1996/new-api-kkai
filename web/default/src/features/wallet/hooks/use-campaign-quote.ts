import { useQuery } from '@tanstack/react-query'
import { useEffect } from 'react'

import { useDebounce } from '@/hooks/use-debounce'

import type { ActiveCampaign } from '../lib/campaign'
import { quoteWalletPayment, WalletPaymentError } from '../payment-flow-api'
import { useWalletPaymentIdentity } from './use-wallet-payment-flow'

// Quote only the most recent valid cash amount. A cached quote remains bound
// to its buyer, group price and campaign, even across a scheduled switch.
export function useCampaignQuote(
  campaign: ActiveCampaign,
  method: string | undefined,
  minor: number | null,
  refresh?: () => Promise<unknown>
) {
  const identity = useWalletPaymentIdentity()
  const debounced = useDebounce(minor, 300)
  const ready = !!method && minor !== null && debounced === minor
  const query = useQuery({
    queryKey: [
      'wallet-payment',
      ...identity,
      'campaign-quote',
      campaign.version,
      campaign.unit_price,
      campaign.presets[0].credit.unit,
      method,
      debounced,
    ],
    enabled: ready,
    queryFn: async ({ signal }) => {
      if (!method || debounced === null) {
        throw new Error('Missing campaign amount or channel')
      }
      const result = await quoteWalletPayment(
        {
          payment_provider: 'epay',
          payment_method: method,
          paid_minor: String(debounced),
          campaign_version: campaign.version,
        },
        signal
      )
      const terms = result.campaign
      const preset = campaign.presets.find((p) => p.paid_minor === debounced)
      if (
        !terms ||
        terms.name !== campaign.name ||
        terms.rate_bps !== campaign.rate_bps ||
        terms.ends_at !== campaign.ends_at ||
        (preset &&
          (preset.credit.amount !== result.credit_display?.amount ||
            preset.credit.unit !== result.credit_display.unit))
      ) {
        throw new WalletPaymentError('QUOTE_STALE')
      }
      return result
    },
    networkMode: 'always',
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
    staleTime: (query) =>
      Math.max(
        0,
        ((query.state.data?.expires_at ?? 0) -
          (query.state.data?.server_time ?? 0)) *
          1000
      ),
  })
  const quote =
    ready && query.isSuccess && !query.isFetching ? query.data : undefined
  const expires =
    query.dataUpdatedAt +
    ((quote?.expires_at ?? 0) - (quote?.server_time ?? 0)) * 1000
  const { refetch } = query
  const rejected =
    query.error instanceof WalletPaymentError &&
    ['QUOTE_STALE', 'CLIENT_UPGRADE_REQUIRED'].includes(query.error.code)
  useEffect(() => {
    if (rejected) void refresh?.()
  }, [rejected, refresh])
  useEffect(() => {
    if (!quote) return
    const timer = setTimeout(
      () => {
        void refresh?.()
        void refetch()
      },
      Math.max(0, expires - Date.now())
    )
    return () => clearTimeout(timer)
  }, [quote, expires, refresh, refetch])
  return {
    ready,
    quote,
    expires,
    refetch,
    error: query.error,
    errorUpdatedAt: query.errorUpdatedAt,
    fetching: query.isFetching,
  }
}

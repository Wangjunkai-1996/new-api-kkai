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
import { createFileRoute } from '@tanstack/react-router'
import { z } from 'zod'

import { MembershipCenter } from '@/features/membership'
import {
  CreditLedger,
  type LedgerFilter,
} from '@/features/quality/credit-ledger'
import { useMainAccount } from '@/features/quality/hooks'
import { creditLedgerSearch } from '@/lib/wallet-return'

export const Route = createFileRoute('/_authenticated/membership/')({
  validateSearch: z.object({
    ...creditLedgerSearch,
    quality_destination: z
      .enum(['membership', 'subscription'])
      .optional()
      .catch(undefined),
    order: z
      .string()
      .regex(/^[A-Za-z0-9_-]{1,128}$/)
      .optional()
      .catch(undefined),
  }),
  component: MembershipRoute,
})

function MembershipRoute() {
  const search = Route.useSearch()
  const { order } = search
  const navigate = Route.useNavigate()
  const mainAccount = useMainAccount()
  const allowCredits = mainAccount && !order
  const open = allowCredits && search.quality === 'credits'
  function showLedger(filter?: LedgerFilter) {
    void navigate({
      search: {
        quality: 'credits',
        quality_destination:
          filter?.destination === 'subscription'
            ? 'subscription'
            : 'membership',
        quality_delivery_day: filter?.day,
        quality_page: filter?.page,
      },
      resetScroll: false,
    })
  }
  return (
    <MembershipCenter
      key={order}
      initialTradeNo={order}
      onToggleCredits={
        allowCredits
          ? () => {
              if (open) {
                void navigate({ search: {}, resetScroll: false, replace: true })
              } else {
                showLedger()
              }
            }
          : undefined
      }
      creditLedger={
        open ? (
          <CreditLedger
            destination={search.quality_destination ?? 'membership'}
            day={search.quality_delivery_day}
            page={search.quality_page}
            onChange={showLedger}
          />
        ) : null
      }
      onPaymentReturnHandled={() =>
        void navigate({ search: {}, replace: true })
      }
    />
  )
}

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

import { useSiteConfig } from '@/features/site-config'
import { useStatus } from '@/hooks/use-status'
import { useAuthStore } from '@/stores/auth-store'

export function useMainAccount() {
  const user = useAuthStore(
    ({ auth }) =>
      auth.bootstrapState === 'complete' && auth.session?.sid && auth.user?.id
  )
  const site = useSiteConfig()
  const { status, isPlaceholderData, error } = useStatus()
  return (
    Boolean(user) &&
    site.data?.tenant_id === 0 &&
    !site.error &&
    !error &&
    !isPlaceholderData &&
    status?.quality_available === true
  )
}

export function useLabels() {
  const { t } = useTranslation()
  const labels: Record<string, string> = {
    awaiting_charge: t('Awaiting charge'),
    pending: t('Pending daily settlement'),
    review: t('Under review'),
    credited: t('Credited'),
    partial: t('Partially credited'),
    excluded: t('Not eligible'),
    membership: t('Membership quota'),
    wallet: t('Wallet balance'),
    subscription: t('Subscription'),
    before_start: t('Before degradation'),
    at_or_after_end: t('After recovery'),
    not_covered: t('Group not covered'),
    non_gpt: t('Non-GPT request'),
    no_charge: t('No charge'),
    already_refunded: t('Already refunded'),
    invalid_charge: t('Under review'),
    unmatched_credit: t('Under review'),
    missing_evidence: t('Missing evidence'),
  }
  return (code: string) => labels[code] ?? code
}

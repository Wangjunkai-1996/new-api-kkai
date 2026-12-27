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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { Gift, History, RefreshCw, WalletCards, Users } from 'lucide-react'
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { statusQueryOptions } from '@/lib/status-query'
import { cn } from '@/lib/utils'

import { getMyInvitationCode } from './api'
import { requireInvitationData } from './api/result'
import { InvitationSummary } from './components/user/invitation-summary'
import { RebateRecords } from './components/user/rebate-records'
import { RebateRequests } from './components/user/rebate-requests'
import { RebateTransfer } from './components/user/rebate-transfer'
import { SalesCustomers } from './components/user/sales-customers'
import { TopupRebatePolicySummary } from './components/user/topup-rebate-policy-summary'
import { useInvitationFeatureStatus } from './hooks/use-invitation-feature-status'

type InvitationTab = 'invite' | 'customers' | 'records' | 'rebate'

export const Invitations = () => {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const navigate = useNavigate()
  const search = useSearch({ from: '/_authenticated/invitations/' })
  const feature = useInvitationFeatureStatus()
  const status = useQuery(statusQueryOptions)
  const invitationQuery = useQuery({
    queryKey: ['kkai', 'invitations', 'my-code', feature.userId],
    enabled: feature.userVisible && !feature.historyOnly,
    queryFn: async ({ signal }) => {
      const stats = requireInvitationData(
        await getMyInvitationCode({ signal, disableDuplicate: true }),
        'Failed to load invitation code'
      )
      if (typeof stats?.invitationCode !== 'string') {
        throw new Error('Failed to load invitation code')
      }
      return stats
    },
  })
  const requestedTab = (search.tab ??
    (feature.salesVisible ? 'customers' : 'invite')) as InvitationTab
  const activeTab =
    (requestedTab === 'records' && !feature.rebateRecordsVisible) ||
    (requestedTab === 'rebate' && !feature.rebateManagementVisible)
      ? 'invite'
      : requestedTab

  useEffect(() => {
    if (
      !feature.userId ||
      feature.isPending ||
      feature.accessError ||
      feature.userVisible
    ) {
      return
    }
    void navigate({ to: '/wallet', replace: true })
  }, [
    feature.userId,
    feature.isPending,
    feature.accessError,
    feature.userVisible,
    navigate,
  ])

  if (feature.accessError) {
    return (
      <ErrorState
        title={
          feature.query.isError
            ? t('Failed to load invitation settings')
            : t('Failed to load sales account')
        }
        description={feature.accessError.message}
        onRetry={() => void feature.retryAccess()}
      />
    )
  }

  if (!feature.userVisible) return null
  if (feature.historyOnly) {
    return (
      <SectionPageLayout>
        <SectionPageLayout.Title>{t('Claim rebates')}</SectionPageLayout.Title>
        <SectionPageLayout.Content>
          <RebateRequests includeCash key={feature.userId} />
        </SectionPageLayout.Content>
      </SectionPageLayout>
    )
  }
  const claimLabel =
    feature.cashEnabled || feature.hasCashHistory
      ? t('Claim rebates')
      : t('Transfer to Balance')

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        {feature.salesVisible ? t('Sales Invitations') : t('Invitation Rebate')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button
          type='button'
          size='icon-sm'
          variant='outline'
          disabled={feature.query.isFetching}
          aria-label={t('Refresh')}
          title={t('Refresh')}
          onClick={() =>
            void queryClient.invalidateQueries({
              queryKey: ['kkai', 'invitations'],
            })
          }
        >
          <RefreshCw
            className={cn(feature.query.isFetching && 'animate-spin')}
          />
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <TopupRebatePolicySummary
          query={invitationQuery}
          orderRebateEnabled={feature.confirmedOrderRebateEnabled}
          walletRefundEnabled={
            status.isSuccess && status.data?.wallet_refund_new_enabled === true
          }
          cashEnabled={feature.cashEnabled}
          signupRewardEnabled={feature.status.invitationSignupRewardEnabled}
        />
        <Tabs
          value={activeTab}
          onValueChange={(value) =>
            void navigate({
              to: '/invitations',
              search: { tab: value as InvitationTab },
            })
          }
        >
          <TabsList className='mb-4 h-auto max-w-full flex-wrap justify-start'>
            <TabsTrigger value='invite'>
              <Gift aria-hidden='true' />
              {t('My Invitation')}
            </TabsTrigger>
            <TabsTrigger value='customers'>
              <Users aria-hidden='true' />
              {t('Invited Customers')}
            </TabsTrigger>
            {feature.rebateRecordsVisible && (
              <TabsTrigger value='records'>
                <History aria-hidden='true' />
                {t('Rebate Records')}
              </TabsTrigger>
            )}
            {feature.rebateManagementVisible && (
              <TabsTrigger value='rebate'>
                <WalletCards aria-hidden='true' />
                {feature.salesVisible ? t('Rebate Requests') : claimLabel}
              </TabsTrigger>
            )}
          </TabsList>
          <TabsContent value='invite'>
            <InvitationSummary
              key={feature.userId}
              query={invitationQuery}
              showRebates={
                !feature.salesVisible && feature.rebateRecordsVisible
              }
            />
          </TabsContent>
          <TabsContent key={feature.userId} value='customers'>
            <SalesCustomers sales={feature.salesVisible} />
          </TabsContent>
          {feature.rebateRecordsVisible && (
            <TabsContent key={`records-${feature.userId}`} value='records'>
              <RebateRecords sales={feature.salesVisible} />
            </TabsContent>
          )}
          {feature.rebateManagementVisible && (
            <TabsContent
              key={`rebate-${feature.userId}`}
              value='rebate'
              className='space-y-4'
            >
              {(feature.salesVisible ||
                feature.status.rebateToBalanceEnabled ||
                feature.cashEnabled) && (
                <RebateTransfer
                  cashEnabled={feature.cashEnabled}
                  hasCashHistory={feature.hasCashHistory}
                  capabilities={feature.cashouts}
                  capabilityError={feature.cashoutQuery.isError}
                  balanceEnabled={
                    feature.status.rebateToBalanceEnabled ||
                    feature.salesVisible
                  }
                  sales={feature.salesVisible}
                  disabled={feature.salesVisible && !feature.salesActive}
                />
              )}
              <RebateRequests
                includeCash={feature.cashEnabled || feature.hasCashHistory}
              />
            </TabsContent>
          )}
        </Tabs>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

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
import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import {
  ArrowRight,
  Check,
  ChevronDown,
  ChevronUp,
  Copy,
  FileText,
  KeyRound,
  RadioTower,
  BookOpen,
} from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { getInvoicePolicy, invoiceKey } from '@/features/invoice/api'
import {
  fetchTokenKey,
  getApiKeys,
  getTokenConnection,
  getTokenModels,
  type TokenConnection,
} from '@/features/keys/api'
import { API_KEY_STATUS } from '@/features/keys/constants'
import { NON_TEXT_MODEL } from '@/features/keys/lib/cc-switch-defaults'
import { buildCurlCommand } from '@/features/keys/lib/connection-example'
import { overviewConnectionKey } from '@/features/keys/lib/connection-query'
import { useSiteConfig } from '@/features/site-config'
import { useBalanceVisibility } from '@/features/wallet/hooks/use-balance-visibility'
import { useWalletBalance } from '@/features/wallet/hooks/use-wallet-balance'
import { useConsoleContract } from '@/hooks/use-console-contract'
import { useSidebarConfig } from '@/hooks/use-sidebar-config'
import { useSidebarData } from '@/hooks/use-sidebar-data'
import { useStatus } from '@/hooks/use-status'
import { copyToClipboard } from '@/lib/copy-to-clipboard'
import { handleServerError } from '@/lib/handle-server-error'
import {
  getConfiguredApiAddress,
  getCurrentHost,
  publicApiAddress,
} from '@/lib/host-scope'
import { getModuleAccessFromStatus } from '@/lib/nav-modules'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import '@/styles/dashboard-cockpit.css'

import {
  useApiInfo,
  useOverviewAnnouncements,
  useDashboardContentVisibility,
} from '../../hooks/use-status-data'
import {
  AnnouncementsPanel,
  PinnedAnnouncementBar,
} from './announcements-panel'
import { ApiInfoPanel } from './api-info-panel'
import { FAQPanel } from './faq-panel'
import { MembershipOverviewPanel } from './membership-overview-panel'
import { OverviewDirectory } from './overview-directory'
import { PerformanceHealthPanel } from './performance-health-panel'
import { SummaryCards } from './summary-cards'
import { UptimePanel } from './uptime-panel'
import { UsageTrendPanel } from './usage-trend-panel'

const SETUP_GUIDE_VISIBILITY_STORAGE_KEY =
  'dashboard_overview_setup_guide_expanded'

function getSavedSetupGuideExpanded(): boolean | null {
  if (typeof window === 'undefined') return null
  const saved = window.localStorage.getItem(SETUP_GUIDE_VISIBILITY_STORAGE_KEY)
  if (saved === 'expanded') return true
  if (saved === 'collapsed') return false
  return null
}

function saveSetupGuideExpanded(expanded: boolean): void {
  if (typeof window === 'undefined') return
  window.localStorage.setItem(
    SETUP_GUIDE_VISIBILITY_STORAGE_KEY,
    expanded ? 'expanded' : 'collapsed'
  )
}

function isActiveKey(token: NonNullable<TokenConnection['preferred']>) {
  return (
    token.id > 0 &&
    token.status === API_KEY_STATUS.ENABLED &&
    (token.expired_time === -1 || token.expired_time > Date.now() / 1000) &&
    (token.unlimited_quota || token.remain_quota > 0)
  )
}

async function getOverviewConnection(
  signal: AbortSignal,
  supportsConnection: boolean
): Promise<TokenConnection> {
  if (supportsConnection) {
    const { data } = requireServerSuccess(await getTokenConnection(signal))
    if (!data?.preferred || !isActiveKey(data.preferred)) {
      return { total: data?.total ?? 0 }
    }
    return data
  }

  // Older backends expose only the paginated list and per-key models.
  let firstActive: TokenConnection['preferred']
  let total = 0
  let lastPage = 1
  for (let p = 1; p <= lastPage; p++) {
    signal.throwIfAborted()
    const page = requireServerSuccess(
      await getApiKeys({ p, size: 50 }, signal)
    ).data
    if (!page?.items?.length) break
    if (p === 1) {
      total = page.total
      lastPage = Math.ceil(total / (page.page_size || page.items.length))
    }
    for (const token of page.items) {
      if (!isActiveKey(token)) continue
      firstActive ??= token
      // The token endpoint resolves group routing, model aliases and allowlists.
      signal.throwIfAborted()
      const models = requireServerSuccess(
        await getTokenModels(token.id, signal)
      ).data
      // The endpoint does not guarantee order between preview and copy.
      const model = models
        ?.filter(
          (name) => name.trim() && !NON_TEXT_MODEL.test(name.toLowerCase())
        )
        .sort()[0]
      if (model && isActiveKey(token)) return { preferred: token, model, total }
    }
  }
  return {
    preferred:
      firstActive && isActiveKey(firstActive) ? firstActive : undefined,
    model: undefined,
    total,
  }
}

export function OverviewDashboard() {
  const { t } = useTranslation()
  const { data: site } = useSiteConfig()
  const { status } = useStatus()
  const user = useAuthStore((state) => state.auth.user)
  const authReady = useAuthStore(
    (state) => state.auth.bootstrapState === 'complete'
  )
  const host = getCurrentHost()
  const mainSite = site?.tenant_id === 0
  const isTenant = !!site?.tenant_id
  const isAdmin = mainSite && (user?.role ?? 0) >= ROLE.ADMIN
  const { items: apiInfoItems } = useApiInfo()
  const panels = useDashboardContentVisibility()
  const notices = useOverviewAnnouncements(
    isTenant ? (site.announcement?.trim() ?? '') : undefined
  )
  const showNotices = isTenant
    ? !!notices.notices.length
    : mainSite && panels.announcements
  const sidebar = useSidebarData()
  const routes = new Set(
    useSidebarConfig(sidebar.navGroups).flatMap((group) =>
      group.items.map((item) => item.url)
    )
  )
  if (getModuleAccessFromStatus(status ?? null, 'pricing').enabled) {
    routes.add('/pricing')
  }
  const [hidden, setHidden] = useBalanceVisibility()
  const balance = useWalletBalance({
    enabled: authReady && routes.has('/wallet'),
  })
  const invoicePolicy = useQuery({
    queryKey: [...invoiceKey(user?.id), 'policy'],
    queryFn: getInvoicePolicy,
    enabled: authReady && mainSite && routes.has('/invoices'),
    staleTime: 60_000,
    retry: false,
    meta: { errorToast: false },
  })
  const [copying, setCopying] = useState(false)
  const [manualExpanded, setManualExpanded] = useState(
    getSavedSetupGuideExpanded
  )
  const guideId = useId()
  const toggleRef = useRef<HTMLButtonElement>(null)
  const keysEnabled = Boolean(
    site && user && !user.tenant_owner && routes.has('/keys')
  )
  const { contract, loading: contractLoading } = useConsoleContract()
  const supportsConnection =
    contract?.capabilities.includes('token_connection') ?? false
  const keys = useQuery({
    queryKey: overviewConnectionKey(user?.id ?? 0),
    queryFn: ({ signal }) => getOverviewConnection(signal, supportsConnection),
    staleTime: 60_000,
    retry: false,
    enabled: keysEnabled && !contractLoading,
    refetchInterval: (query) => {
      const expires = query.state.data?.preferred?.expired_time
      if (!expires || expires === -1 || query.state.status === 'error') {
        return false
      }
      return Math.min(
        2_147_483_647,
        Math.max(1000, expires * 1000 - Date.now())
      )
    },
  })

  const connection = keysEnabled && !keys.isError ? keys.data : undefined
  const preferred = connection?.preferred
  const model = connection?.model
  const address =
    apiInfoItems[0]?.url ||
    getConfiguredApiAddress(status) ||
    publicApiAddress(window.location.origin)
  const base = address
    .trim()
    .replace(/\/+$/, '')
    .replace(/\/chat\/completions$/, '')
  const gateway = base.endsWith('/v1') ? base : `${base}/v1`
  const endpoint = `${gateway}/chat/completions`
  let keyStatus = t('No active API key')
  if (keys.isPending) keyStatus = t('Loading')
  if (keys.isError) keyStatus = t('Not available')
  const mask =
    preferred?.key && preferred.key.length > 10
      ? `sk-${preferred.key.slice(0, 4)}••••${preferred.key.slice(-4)}`
      : 'sk-••••'
  const steps = [
    {
      title: t('Create API Key'),
      description: t('Create a key for your app or service'),
      to: '/keys',
      done: !!preferred,
    },
    {
      title: t('Add credits'),
      description: t('Keep enough balance before production traffic'),
      to: '/wallet',
      done:
        (balance.data?.quota ?? user?.quota ?? 0) > 0 ||
        (balance.data?.used_quota ?? user?.used_quota ?? 0) > 0,
    },
    {
      title: t('Send a request'),
      description: t('Copy ready-to-run curl'),
      to: routes.has('/playground') ? '/playground' : '/keys',
      done: (balance.data?.request_count ?? user?.request_count ?? 0) > 0,
    },
  ] as const
  const completed = steps.filter((step) => step.done).length
  const complete = completed === steps.length
  const showGuide = keysEnabled && keys.isFetched
  const expanded = showGuide && (manualExpanded ?? !complete)
  const shortcuts = [
    { title: t('API Keys'), to: '/keys', icon: KeyRound },
    { title: t('Usage Logs'), to: '/usage-logs', icon: FileText },
    { title: t('Usage guide'), to: '/usage-guide', icon: BookOpen },
    { title: t('Pricing'), to: '/pricing', icon: BookOpen },
    { title: t('Channels'), to: '/channels', icon: RadioTower },
  ] as const

  const toggleGuide = () => {
    setManualExpanded(!expanded)
    saveSetupGuideExpanded(!expanded)
    if (expanded && complete) toggleRef.current?.focus()
  }

  const copyRequest = async () => {
    if (!preferred || !model || copying) return
    setCopying(true)
    try {
      // Only reveal the exact key and model the user saw before clicking.
      const fresh = await keys.refetch({ throwOnError: true })
      if (useAuthStore.getState().auth.user?.id !== user?.id) return
      if (
        fresh.data?.preferred?.id !== preferred.id ||
        fresh.data.model !== model
      ) {
        toast.error(
          t(
            'The requested record is no longer available. Refresh and try again.'
          )
        )
        return
      }
      const key = requireServerSuccess(await fetchTokenKey(preferred.id)).data
        ?.key
      if (useAuthStore.getState().auth.user?.id !== user?.id) return
      const ok =
        key &&
        isActiveKey(fresh.data.preferred) &&
        (await copyToClipboard(
          buildCurlCommand(endpoint, model, `sk-${key}`, 'overview')
        ))
      if (ok) toast.success(t('Copied to clipboard'))
      else toast.error(t('Failed to copy to clipboard'))
    } catch (error) {
      handleServerError(error, t('Failed to copy to clipboard'))
    } finally {
      setCopying(false)
    }
  }
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>
        <span className='dashboard-heading'>{t('Overview')}</span>
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        {showGuide && complete && (
          <Button
            ref={toggleRef}
            variant='ghost'
            size='sm'
            aria-expanded={expanded}
            aria-controls={guideId}
            onClick={toggleGuide}
          >
            {t('Setup guide')}
          </Button>
        )}
        {routes.has('/dashboard/models') && (
          <Link
            className='text-xs font-medium'
            to='/dashboard/$section'
            params={{ section: 'models' }}
          >
            {t('Model Call Analytics')}
          </Link>
        )}
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='dashboard-cockpit'>
          {showNotices && <PinnedAnnouncementBar data={notices} />}
          {showGuide && (
            <div id={guideId} hidden={!expanded} className='surface'>
              {expanded && (
                <div className='onboard-strip'>
                  <div className='onboard-intro'>
                    <h3 className='font-semibold'>
                      {t('Build on your API gateway in minutes')}
                    </h3>
                    <button
                      className='flex items-center gap-1 text-xs text-[var(--subtle)]'
                      type='button'
                      aria-controls={guideId}
                      aria-expanded
                      onClick={toggleGuide}
                    >
                      <ChevronUp size={14} />
                      {t('Hide setup guide')}
                    </button>
                  </div>
                  {steps.map((step, index) => {
                    const content = (
                      <>
                        <span className='step-index'>
                          {step.done ? (
                            <Check size={14} aria-label={t('Completed')} />
                          ) : (
                            index + 1
                          )}
                        </span>
                        <span>
                          <strong className='block text-[12.5px]'>
                            {step.title}
                          </strong>
                          <span className='soft'>{step.description}</span>
                        </span>
                      </>
                    )
                    return routes.has(step.to) ? (
                      <Link
                        className='onboard-step'
                        key={step.title}
                        to={step.to}
                      >
                        {content}
                      </Link>
                    ) : (
                      <div className='onboard-step' key={step.title}>
                        {content}
                      </div>
                    )
                  })}
                </div>
              )}
            </div>
          )}
          {showGuide && (complete ? expanded : !expanded) && (
            <div className='pair'>
              {!expanded && (
                <div>
                  <strong>
                    {t('Setup progress: {{completed}}/{{total}}', {
                      completed,
                      total: steps.length,
                    })}
                  </strong>
                  <p className='soft'>
                    {t('Setup guide is collapsed. Expand it anytime.')}
                  </p>
                </div>
              )}
              <div className='flex flex-wrap gap-1.5'>
                {shortcuts
                  .filter(
                    (action) =>
                      routes.has(
                        action.to === '/usage-logs'
                          ? '/usage-logs/common'
                          : action.to
                      ) &&
                      (action.to !== '/channels' || isAdmin)
                  )
                  .map((action) => (
                    <Button
                      key={action.to}
                      variant='outline'
                      size='sm'
                      className='tiny-btn gap-1'
                      render={<Link to={action.to} />}
                    >
                      <action.icon size={13} />
                      {action.title}
                    </Button>
                  ))}
                {!expanded && (
                  <button
                    type='button'
                    className='tiny-btn'
                    onClick={toggleGuide}
                    aria-expanded={false}
                    aria-controls={guideId}
                  >
                    <ChevronDown size={13} />
                    {t('Show setup guide')}
                  </button>
                )}
              </div>
            </div>
          )}
          <div className='top-grid'>
            <SummaryCards
              balance={balance.data}
              hidden={hidden}
              onToggle={() => setHidden(!hidden)}
              wallet={routes.has('/wallet')}
              invoices={
                authReady &&
                mainSite &&
                routes.has('/invoices') &&
                invoicePolicy.data?.enabled === true
              }
              logs={routes.has('/usage-logs/common')}
            >
              <div className='quick-connect-strip'>
                <div className='endpoint-pair'>
                  <div className='ep-item'>
                    <span className='ep-label'>{t('API gateway')}</span>
                    <span className='ep-code text-[var(--cyan)]'>
                      {gateway}
                    </span>
                    <button
                      type='button'
                      className='tiny-btn'
                      onClick={async () => {
                        if (await copyToClipboard(gateway)) {
                          toast.success(t('Copied to clipboard'))
                        } else toast.error(t('Failed to copy to clipboard'))
                      }}
                    >
                      {t('Copy')}
                    </button>
                  </div>
                  {keysEnabled && (
                    <div className='ep-item'>
                      <span className='ep-label'>{t('Preferred key')}</span>
                      {preferred ? (
                        <>
                          <span className='ep-code'>{mask}</span>
                          <span className='soft'>{preferred.name}</span>
                        </>
                      ) : (
                        <span>{keyStatus}</span>
                      )}
                    </div>
                  )}
                </div>
                {keysEnabled && (
                  <div className='flex flex-wrap gap-1.5'>
                    {keys.isError && (
                      <button
                        type='button'
                        className='tiny-btn'
                        onClick={() => void keys.refetch()}
                      >
                        {t('Retry')}
                      </button>
                    )}
                    <button
                      type='button'
                      className='tiny-btn gap-1'
                      disabled={copying || !preferred || !model}
                      onClick={copyRequest}
                    >
                      <Copy size={12} />
                      {t('Copy cURL test')}
                    </button>
                    <Link className='tiny-btn gap-1' to='/keys'>
                      {t('Manage keys')}
                      <ArrowRight size={12} />
                    </Link>
                  </div>
                )}
                {expanded && (
                  <div className='w-full min-w-0'>
                    <div className='pair soft'>
                      <strong>{t('First API request')}</strong>
                      <span>
                        {t('Model selected')} · {model || '—'}
                      </span>
                    </div>
                    {preferred && model ? (
                      <pre className='mono mt-2 overflow-auto text-xs'>
                        {buildCurlCommand(endpoint, model, mask, 'overview')
                          .split('\n')
                          .map((line) => (
                            <code key={line} className='block'>
                              {line}
                            </code>
                          ))}
                      </pre>
                    ) : (
                      <p>
                        {preferred
                          ? t('No models available')
                          : t('Create an API key to unlock the real request')}
                      </p>
                    )}
                  </div>
                )}
              </div>
            </SummaryCards>
            {authReady && user && mainSite && routes.has('/membership') && (
              <MembershipOverviewPanel hidden={hidden} />
            )}
          </div>
          {authReady && user && site && (
            <UsageTrendPanel
              key={`${host}:${user.id}:${user.role}:${isAdmin}`}
              host={host}
              userId={user.id}
              role={user.role}
              isAdmin={isAdmin}
              hidden={hidden}
              showGuide={routes.has('/usage-guide')}
              showStudio={routes.has('/image-studio/create')}
            />
          )}
          <div className='lower-grid'>
            {showNotices && <AnnouncementsPanel data={notices} />}
            {site && (
              <OverviewDirectory
                routes={routes}
                contact={site?.contact}
                keyCount={connection?.total}
              />
            )}
          </div>
          {isAdmin && <PerformanceHealthPanel />}
          <div className='grid min-w-0 gap-4 empty:hidden lg:grid-cols-2'>
            {panels.apiInfo && <ApiInfoPanel />}
            {panels.faq && <FAQPanel />}
            {panels.uptimeKuma && <UptimePanel />}
          </div>
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}

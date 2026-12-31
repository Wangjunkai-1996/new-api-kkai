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
import {
  Activity,
  BadgeCheck,
  BookOpen,
  Box,
  ClipboardList,
  CreditCard,
  Crown,
  FileText,
  Film,
  FlaskConical,
  HandCoins,
  Images,
  Key,
  LayoutDashboard,
  MessageSquare,
  Puzzle,
  Radio,
  Receipt,
  ServerCog,
  Settings,
  ShieldCheck,
  Ticket,
  User,
  Users,
  Wallet,
  Workflow,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type { SidebarBadges, SidebarData } from '@/components/layout/types'
import { useImageStudioAccess } from '@/features/image-studio/hooks/use-image-studio-access'
import { useInvitationFeatureStatus } from '@/features/invitations/hooks/use-invitation-feature-status'
import { useMainAccount } from '@/features/quality/hooks'
import { useRequestAvailability } from '@/features/requests/use-request-availability'
import { useSiteConfig } from '@/features/site-config'
import { useVideoStudioAccess } from '@/features/video-studio/hooks/use-video-studio-access'
import { useConsoleContract } from '@/hooks/use-console-contract'
import { hasPermission } from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

const TENANT_CONSOLE_ROUTES = new Set([
  '/dashboard/overview',
  '/dashboard/models',
  '/keys',
  '/usage-guide',
  '/usage-logs/common',
  '/wallet',
  '/profile',
])

/**
 * Root navigation groups for the application sidebar.
 *
 * These are shown when the URL does not match any nested sidebar view
 * registered in `layout/lib/sidebar-view-registry.ts`.
 */
export function useSidebarData(badges: SidebarBadges = {}): SidebarData {
  const { t } = useTranslation()
  const protection = useMainAccount()
  const { contract } = useConsoleContract()
  const { data: site } = useSiteConfig()
  const user = useAuthStore((state) => state.auth.user)
  const isTenant = (site?.tenant_id ?? 0) > 0
  const invitationFeature = useInvitationFeatureStatus(
    Boolean(site) && !isTenant
  )
  const imageStudio = useImageStudioAccess()
  const videoStudio = useVideoStudioAccess()
  const requestAvailability = useRequestAvailability()

  const sidebar: SidebarData = {
    navGroups: [
      {
        id: 'chat',
        title: t('Chat'),
        items: [
          {
            title: t('Playground'),
            url: '/playground',
            icon: FlaskConical,
          },
          ...(videoStudio.available
            ? [
                {
                  title: t('videoStudio.title'),
                  url: '/video-studio/create',
                  activeUrls: ['/video-studio'],
                  icon: Film,
                },
              ]
            : []),
          ...(imageStudio.available
            ? [
                {
                  title: t('imageStudio.title'),
                  url: '/image-studio/create',
                  activeUrls: ['/image-studio'],
                  icon: Images,
                },
              ]
            : []),
          {
            title: t('Chat'),
            icon: MessageSquare,
            type: 'chat-presets',
          },
        ],
      },
      {
        id: 'general',
        title: t('General'),
        items: [
          {
            title: t('Overview'),
            url: '/dashboard/overview',
            icon: Activity,
          },
          {
            title: t('Dashboard'),
            url: '/dashboard/models',
            icon: LayoutDashboard,
          },
          {
            title: t('API Keys'),
            url: '/keys',
            icon: Key,
          },
          {
            title: t('Usage guide'),
            url: '/usage-guide',
            icon: BookOpen,
          },
          {
            title: t('Usage Logs'),
            url: '/usage-logs/common',
            icon: FileText,
          },
          {
            title: t('Group Status'),
            url: '/group-status',
            icon: BadgeCheck,
          },
          {
            title: t('Audit Logs'),
            url: '/usage-logs/audit',
            icon: ClipboardList,
          },
          {
            title: t('Video Works'),
            url: '/usage-logs/task',
            activeUrls: ['/usage-logs/drawing'],
            configUrls: ['/usage-logs/drawing', '/usage-logs/task'],
            icon: Film,
          },
        ],
      },
      {
        id: 'personal',
        title: t('Personal'),
        items: [
          ...(requestAvailability.available
            ? [
                {
                  title: t('My requests'),
                  url: '/requests',
                  icon: MessageSquare,
                },
              ]
            : []),
          {
            title: t('Membership center'),
            url: '/membership',
            icon: Crown,
          },
          ...(!isTenant
            ? [
                {
                  title: t('Invoice center'),
                  url: '/invoices',
                  activeUrls: ['/invoices'],
                  icon: FileText,
                },
              ]
            : []),
          {
            title: t('Wallet'),
            url: '/wallet',
            icon: Wallet,
          },
          ...(protection
            ? [
                {
                  title: t('GPT protection'),
                  url: '/usage-logs?quality=statements',
                  configUrls: ['/usage-logs/common'],
                  icon: ShieldCheck,
                },
              ]
            : []),
          ...(invitationFeature.userNavigationVisible
            ? [
                {
                  title: invitationFeature.salesVisible
                    ? t('Sales Invitations')
                    : t('Invitation Rebate'),
                  url: '/invitations',
                  icon: HandCoins,
                },
              ]
            : []),
          {
            title: t('Profile'),
            url: '/profile',
            icon: User,
          },
        ],
      },
      {
        id: 'admin',
        title: t('Admin'),
        items: [
          ...(site?.tenant_id === 0
            ? [
                {
                  title: t('Academy management'),
                  url: '/academy-admin',
                  activeUrls: ['/academy-admin'],
                  icon: BookOpen,
                  requiredRole: ROLE.ADMIN,
                },
                {
                  title: t('Shop administration'),
                  url: '/shop-admin',
                  activeUrls: ['/shop-admin'],
                  icon: Box,
                  requiredRole: ROLE.ADMIN,
                },
              ]
            : []),
          ...(!isTenant
            ? [
                {
                  title: t('Invoice management'),
                  url: '/invoice-admin',
                  activeUrls: ['/invoice-admin'],
                  icon: FileText,
                  requiredRole: ROLE.ADMIN,
                },
              ]
            : []),
          ...(requestAvailability.available
            ? [
                {
                  title: t('Request management'),
                  url: '/request-admin',
                  icon: ClipboardList,
                  requiredRole: ROLE.ADMIN,
                },
              ]
            : []),
          {
            title: t('Channels'),
            url: '/channels',
            icon: Radio,
          },
          {
            title: t('Models'),
            url: '/models/metadata',
            icon: Box,
          },
          {
            title: t('Users'),
            url: '/users',
            icon: Users,
          },
          ...(invitationFeature.adminVisible
            ? [
                {
                  title: t('Invitation Operations'),
                  url: '/invitations/admin',
                  icon: HandCoins,
                  requiredRole: ROLE.ADMIN,
                },
              ]
            : []),
          ...(hasPermission(user, 'billing', 'read')
            ? [
                {
                  title: t('All top-up orders'),
                  url: '/wallet?show_history=true&history_scope=admin',
                  icon: Receipt,
                  requiredRole: ROLE.ADMIN,
                },
              ]
            : []),
          {
            title: t('Redemption Codes'),
            url: '/redemption-codes',
            icon: Ticket,
          },
          {
            title: t('Subscriptions'),
            url: '/subscriptions',
            icon: CreditCard,
          },
          {
            title: t('System Info'),
            url: '/system-info',
            icon: ServerCog,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('Plugins'),
            url: '/task-plugins',
            icon: Puzzle,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          ...(contract?.capabilities.includes('request_plugins')
            ? [
                {
                  title: t('Request processing'),
                  url: '/request-processing',
                  icon: Workflow,
                  requiredRole: ROLE.SUPER_ADMIN,
                },
              ]
            : []),
          {
            title: t('System Settings'),
            url: '/system-settings/site',
            activeUrls: ['/system-settings'],
            icon: Settings,
            requiredRole: ROLE.SUPER_ADMIN,
            // Model pricing lives in System Settings.
            badge: badges.modelPricing,
          },
        ],
      },
    ],
  }
  if (isTenant) {
    sidebar.navGroups = sidebar.navGroups
      .map((group) => ({
        ...group,
        items: group.items.filter(
          (item) => item.url && TENANT_CONSOLE_ROUTES.has(item.url)
        ),
      }))
      .filter((group) => group.items.length > 0)
  }
  return sidebar
}

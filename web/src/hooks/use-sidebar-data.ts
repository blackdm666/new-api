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
import {
  Activity,
  BadgePercent,
  BookOpen,
  Box,
  ClipboardList,
  CreditCard,
  FileText,
  FlaskConical,
  Key,
  LayoutDashboard,
  ListTodo,
  MailPlus,
  MessageSquare,
  PanelsTopLeft,
  PlugZap,
  Radio,
  ReceiptText,
  ServerCog,
  Settings,
  Share2,
  ShieldAlert,
  ShieldCheck,
  Store,
  User,
  Users,
  Wallet,
} from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import type { SidebarData } from '@/components/layout/types'
import { useStatus } from '@/hooks/use-status'
import { localizeDocsLink } from '@/lib/docs-link'
import { INFINITE_CANVAS_NAME } from '@/lib/external-links'
import {
  parseHeaderNavModules,
  parseHeaderNavModulesFromStatus,
  type HeaderNavModules,
} from '@/lib/nav-modules'
import { ROLE } from '@/lib/roles'

export function buildSidebarData(
  t: TFunction,
  modules: HeaderNavModules = parseHeaderNavModules(null),
  docsLink?: string
): SidebarData {
  const infiniteCanvas = modules.infiniteCanvas
  return {
    navGroups: [
      {
        id: 'chat',
        title: t('Chat'),
        items: [
          ...(infiniteCanvas.enabled
            ? [
                {
                  title:
                    infiniteCanvas.name === INFINITE_CANVAS_NAME
                      ? t(INFINITE_CANVAS_NAME)
                      : infiniteCanvas.name,
                  url: infiniteCanvas.url,
                  icon: PanelsTopLeft,
                  external: true,
                },
              ]
            : []),
          // 88api: mobile hides the top navigation, so the sidebar repeats
          // the Model Square and Docs header links.
          ...(modules.pricing.enabled
            ? [{ title: t('Model Square'), url: '/pricing', icon: Store }]
            : []),
          {
            title: t('Playground'),
            url: '/playground',
            icon: FlaskConical,
          },
          {
            title: t('Chat'),
            icon: MessageSquare,
            type: 'chat-presets',
          },
          ...(modules.docs !== false
            ? [
                {
                  title: t('Docs'),
                  url: docsLink || '/docs',
                  icon: BookOpen,
                  external: Boolean(docsLink),
                },
              ]
            : []),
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
            title: t('Usage Logs'),
            url: '/usage-logs/common',
            icon: FileText,
          },
          {
            title: t('Audit Logs'),
            url: '/usage-logs/audit',
            icon: ClipboardList,
          },
          {
            title: t('Task Logs'),
            url: '/usage-logs/task',
            activeUrls: ['/usage-logs/drawing'],
            configUrls: ['/usage-logs/drawing', '/usage-logs/task'],
            icon: ListTodo,
          },
        ],
      },
      {
        id: 'personal',
        title: t('Personal'),
        items: [
          {
            title: t('Wallet'),
            url: '/wallet',
            icon: Wallet,
          },
          {
            title: t('Referral Program'),
            url: '/referral',
            icon: Share2,
          },
          {
            title: t('Invoice Requests'),
            url: '/invoices',
            icon: ReceiptText,
          },
          {
            title: t('Profile'),
            url: '/profile',
            icon: User,
          },
          {
            title: t('Security & Access'),
            url: '/security',
            icon: ShieldCheck,
          },
        ],
      },
      {
        id: 'admin',
        title: t('Admin'),
        items: [
          {
            title: t('Channels'),
            url: '/channels',
            icon: Radio,
            requiredRole: ROLE.ADMIN,
          },
          {
            title: t('Models'),
            url: '/models/metadata',
            icon: Box,
            requiredRole: ROLE.ADMIN,
          },
          {
            title: t('Users'),
            url: '/users',
            icon: Users,
            requiredRole: ROLE.ADMIN,
          },
          {
            title: t('Redemption Codes'),
            url: '/redemption-codes',
            icon: BadgePercent,
            requiredRole: ROLE.ADMIN,
            requiredPermission: { resource: 'funds', action: 'redemption' },
          },
          {
            title: t('Subscriptions'),
            url: '/subscriptions',
            icon: CreditCard,
            requiredRole: ROLE.ADMIN,
            requiredPermission: { resource: 'funds', action: 'subscription' },
          },
          {
            title: t('Invoice Management'),
            url: '/admin-invoices',
            icon: ReceiptText,
            requiredRole: ROLE.ADMIN,
          },
          {
            title: t('Affiliate Management'),
            url: '/admin-affiliates',
            icon: Share2,
            requiredRole: ROLE.ADMIN,
          },
          {
            title: t('Email Marketing'),
            url: '/admin-marketing',
            icon: MailPlus,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          // 88api cyberguard: 风控中心
          {
            title: t('CyberGuard'),
            url: '/admin-cyberguard',
            icon: ShieldAlert,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('System Info'),
            url: '/system-info',
            icon: ServerCog,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('Task Plugins'),
            url: '/task-plugins',
            icon: PlugZap,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('System Settings'),
            url: '/system-settings/site',
            activeUrls: ['/system-settings'],
            icon: Settings,
            requiredRole: ROLE.SUPER_ADMIN,
          },
        ],
      },
    ],
  }
}

/**
 * Root navigation groups for the application sidebar.
 *
 * These are shown when the URL does not match any nested sidebar view
 * registered in `layout/lib/sidebar-view-registry.ts`.
 */
export function useSidebarData(): SidebarData {
  const { t, i18n } = useTranslation()
  const { status } = useStatus()
  const modules = useMemo(
    () =>
      parseHeaderNavModulesFromStatus(status as Record<string, unknown> | null),
    [status]
  )
  const docsLink = status?.docs_link as string | undefined
  return buildSidebarData(
    t,
    modules,
    docsLink &&
      localizeDocsLink(docsLink, i18n.resolvedLanguage || i18n.language)
  )
}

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
import { createFileRoute, redirect } from '@tanstack/react-router'
import { z } from 'zod'

import { PublicLayout } from '@/components/layout/components/public-layout'
import { AcademyAdmin } from '@/features/academy/admin'
import { siteConfigQueryOptions } from '@/features/site-config/api'
import { resolveAuthentication } from '@/lib/auth-session'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import '@/styles/academy.css'

export const Route = createFileRoute('/academy-admin')({
  validateSearch: z.object({
    preview: z.boolean().optional().catch(undefined),
    edit: z.number().int().nonnegative().optional().catch(undefined),
  }),
  beforeLoad: async ({ context, location }) => {
    await resolveAuthentication()
    const { auth } = useAuthStore.getState()
    if (!auth.user || !auth.accessToken) {
      throw redirect({ to: '/sign-in', search: { redirect: location.href } })
    }
    if (
      auth.user.role < ROLE.ADMIN ||
      auth.user.tenant_owner ||
      (await context.queryClient.fetchQuery(siteConfigQueryOptions()))
        .tenant_id !== 0
    ) {
      throw redirect({ to: '/403' })
    }
  },
  component: AdminPage,
})
function AdminPage() {
  const { edit, preview } = Route.useSearch()
  const user = useAuthStore((s) => s.auth.user)
  if (!user || user.role < ROLE.ADMIN) return null
  return (
    <PublicLayout fluid showMainContainer={false}>
      <main className='academy'>
        <AcademyAdmin key={user.id} edit={edit} preview={preview} />
      </main>
    </PublicLayout>
  )
}

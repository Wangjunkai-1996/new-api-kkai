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
import { createFileRoute, redirect, Outlet } from '@tanstack/react-router'

import { PublicLayout } from '@/components/layout/components/public-layout'
import { siteConfigQueryOptions } from '@/features/site-config/api'
import { useAuthStore } from '@/stores/auth-store'

import '@/styles/academy.css'

export const Route = createFileRoute('/academy')({
  beforeLoad: async ({ context }) => {
    if (
      (await context.queryClient.fetchQuery(siteConfigQueryOptions()))
        .tenant_id !== 0
    ) {
      throw redirect({ to: '/403' })
    }
  },
  component: AcademyLayout,
})
function AcademyLayout() {
  const user = useAuthStore((s) => s.auth.user?.id)
  return (
    <PublicLayout fluid showMainContainer={false}>
      <main className='academy' key={user ?? 'guest'}>
        <div className='ambient-top' />
        <div className='main-shell wrap page-pad'>
          <Outlet />
        </div>
      </main>
    </PublicLayout>
  )
}

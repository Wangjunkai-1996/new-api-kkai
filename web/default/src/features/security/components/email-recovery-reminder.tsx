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
import { useQueryClient } from '@tanstack/react-query'
import { Mail, X } from 'lucide-react'
import { lazy, Suspense, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useStatus } from '@/hooks/use-status'
import { useAuthStore } from '@/stores/auth-store'

const EmailBindDialog = lazy(async () => ({
  default: (await import('./dialogs/email-bind-dialog')).EmailBindDialog,
}))

export function EmailRecoveryReminder() {
  const { t } = useTranslation()
  const client = useQueryClient()
  const { status } = useStatus()
  const userId = useAuthStore((s) => s.auth.user?.id)
  const sessionId = useAuthStore((s) => s.auth.session?.sid)
  const [open, setOpen] = useState(false)
  const [dismissed, setDismissed] = useState(false)

  if (dismissed || status?.password_login_enabled === false) return null
  return (
    <aside className='bg-muted/60 flex shrink-0 items-center gap-2 border-b px-3 py-2 text-sm sm:px-5'>
      <Mail
        className='text-muted-foreground hidden size-4 shrink-0 sm:block'
        aria-hidden='true'
      />
      <p className='min-w-0 flex-1'>
        {t('Link an email so you can reset your password if you forget it.')}
      </p>
      <Button size='sm' variant='outline' onClick={() => setOpen(true)}>
        {t('Bind Email')}
      </Button>
      <Button
        size='icon-sm'
        variant='ghost'
        aria-label={t('Close')}
        onClick={() => setDismissed(true)}
      >
        <X aria-hidden='true' />
      </Button>
      {open && (
        <Suspense fallback={null}>
          <EmailBindDialog
            open
            onOpenChange={setOpen}
            onSuccess={() =>
              void client.invalidateQueries({
                queryKey: ['profile', userId, sessionId],
              })
            }
          />
        </Suspense>
      )}
    </aside>
  )
}

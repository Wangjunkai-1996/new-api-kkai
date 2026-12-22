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
import { getRouteApi } from '@tanstack/react-router'

import { useAuthStore } from '@/stores/auth-store'

import { ApiKeysDeleteDialog } from './api-keys-delete-dialog'
import { ApiKeysMutateDrawer } from './api-keys-mutate-drawer'
import { useApiKeys } from './api-keys-provider'
import { CCSwitchDialog } from './dialogs/cc-switch-dialog'
import { VideoWebhookDialog } from './dialogs/video-webhook-dialog'

const route = getRouteApi('/_authenticated/keys/')

export function ApiKeysDialogs() {
  const { createModel, createGroup } = route.useSearch()
  const navigate = route.useNavigate()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const { open, setOpen, currentRow, resolvedKey, groupEdit, setGroupEdit } =
    useApiKeys()

  return (
    <>
      <ApiKeysMutateDrawer
        open={!!createModel || open === 'create' || open === 'update'}
        initialModel={createModel}
        initialGroup={createGroup}
        groupEdit={open === 'update' ? groupEdit : undefined}
        onOpenChange={(isOpen) => {
          if (isOpen) return
          if (createModel) {
            void navigate({
              replace: true,
              search: (prev) => ({
                ...prev,
                createModel: undefined,
                createGroup: undefined,
              }),
            })
          }
          setGroupEdit()
          setOpen(null)
        }}
        currentRow={open === 'update' ? currentRow || undefined : undefined}
      />
      <ApiKeysDeleteDialog />
      {open === 'video-webhook' && userId && currentRow && (
        <VideoWebhookDialog
          key={`${userId}:${currentRow.id}`}
          tokenId={currentRow.id}
          close={() => setOpen(null)}
        />
      )}
      <CCSwitchDialog
        open={open === 'cc-switch'}
        onOpenChange={(isOpen) => !isOpen && setOpen(null)}
        tokenKey={resolvedKey}
        tokenId={currentRow?.id || 0}
        tokenName={currentRow?.name}
      />
    </>
  )
}

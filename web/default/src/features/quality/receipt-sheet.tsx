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
import { useNavigate } from '@tanstack/react-router'
import { X } from 'lucide-react'
import { type ReactNode, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetTitle,
} from '@/components/ui/sheet'
import { useMediaQuery } from '@/hooks/use-media-query'

import { useQualityIdentity, useReceipt } from './api'
import { ChargeDetail } from './receipt-detail'
import { useReceiptPreferences } from './receipt-preferences'
import { ReceiptQueryError } from './receipt-query-state'
import { receiptId, type Charge } from './schema'

import './receipt.css'

type SheetProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: string
  children: ReactNode
  onClosed?: () => void
}

export function ReceiptSheet({
  open,
  onOpenChange,
  title,
  children,
  onClosed,
}: SheetProps) {
  const { t } = useTranslation()
  const small = useMediaQuery('(max-width: 540px)')
  const heading = useRef<HTMLHeadingElement>(null)
  const { reduceMotion } = useReceiptPreferences()
  return (
    <Sheet
      open={open}
      onOpenChange={onOpenChange}
      onOpenChangeComplete={(next) => {
        if (!next) onClosed?.()
      }}
    >
      <SheetContent
        side={small ? 'bottom' : 'right'}
        className='qr-sheet'
        showCloseButton={false}
        initialFocus={heading}
        data-reduced={reduceMotion}
      >
        <div className='qr-heading'>
          <SheetTitle ref={heading} tabIndex={-1}>
            {title}
          </SheetTitle>
          <SheetClose
            render={
              <Button variant='ghost' size='icon-sm' aria-label={t('Close')} />
            }
          >
            <X aria-hidden />
          </SheetClose>
        </div>
        <div className='qr-body'>{children}</div>
      </SheetContent>
    </Sheet>
  )
}

function ChargeContent({ id, onClose }: { id: string; onClose: () => void }) {
  const navigate = useNavigate()
  const { t } = useTranslation()
  const valid = receiptId.safeParse(id).success
  const query = useReceipt<Charge>(
    `charges/${encodeURIComponent(id)}`,
    undefined,
    valid
  )
  if (!valid) return <p role='alert'>{t('This record is unavailable.')}</p>
  if (query.isError || query.isPaused) {
    return (
      <ReceiptQueryError
        error={query.error}
        retry={() => void query.refetch()}
      />
    )
  }
  if (!query.data) return <p role='status'>{t('Loading…')}</p>
  if (query.data.charge_id !== id) {
    return <p role='alert'>{t('This record is unavailable.')}</p>
  }
  return (
    <ChargeDetail
      item={query.data}
      onNavigate={onClose}
      onStatement={(statement_id) => {
        onClose()
        void navigate({
          to: '/usage-logs',
          search: { quality: 'statements', statement_id },
        })
      }}
    />
  )
}

export function ChargeSheet({
  chargeId,
  onClose,
}: {
  chargeId?: string
  onClose: () => void
}) {
  const { t } = useTranslation()
  const identity = useQualityIdentity()
  return (
    <AccountSheet
      key={identity}
      chargeId={chargeId}
      onClose={onClose}
      title={t('Request refund receipt')}
    />
  )
}

function AccountSheet({
  chargeId,
  onClose,
  title,
}: {
  chargeId?: string
  onClose: () => void
  title: string
}) {
  const [lastId, setLastId] = useState(chargeId)
  if (chargeId && chargeId !== lastId) setLastId(chargeId)
  return (
    <ReceiptSheet
      open={!!chargeId}
      onClosed={() => setLastId(undefined)}
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title={title}
    >
      {lastId && <ChargeContent key={lastId} id={lastId} onClose={onClose} />}
    </ReceiptSheet>
  )
}

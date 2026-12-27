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
import { nanoid } from 'nanoid'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import type { z } from 'zod'

import { Button } from '@/components/ui/button'
import { useAuthStore } from '@/stores/auth-store'

import {
  CashoutError,
  cashoutAdminPath,
  cashoutUserPath,
  postCashout,
  checkCashoutOperation,
} from './api'
import { cashoutErrorLabel } from './status'

export const invitationKey = ['kkai', 'invitations'] as const

export function useCashoutActor() {
  return useAuthStore(
    (state) =>
      `${state.auth.user?.id ?? ''}:${state.auth.user?.role ?? ''}:${state.auth.session?.sid ?? ''}`
  )
}

export function useCashoutCommand(props: {
  admin?: boolean
  id?: string
  onRefresh: () => void
  onRecovered?: (result: unknown) => void
  onForbidden: () => void
}) {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const client = useQueryClient()
  const base = props.admin ? cashoutAdminPath : cashoutUserPath
  const storageKey = `pending-cashout:${userId}:${base}:${props.id ?? 'new'}`
  const [unresolved, setUnresolved] = useState<string>(() => {
    try {
      return sessionStorage.getItem(storageKey) ?? ''
    } catch {
      return ''
    }
  })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const running = useRef(false)
  const live = useRef(true)
  const request = useRef<AbortController | null>(null)
  useEffect(() => {
    live.current = true
    return () => {
      live.current = false
      // StrictMode immediately reconnects effects on the same instance.
      queueMicrotask(() => {
        if (!live.current) request.current?.abort()
      })
    }
  }, [])

  const remember = (key: string) => {
    if (live.current) setUnresolved(key)
    try {
      if (key) sessionStorage.setItem(storageKey, key)
      else sessionStorage.removeItem(storageKey)
    } catch {
      /* The in-memory key remains available. */
    }
  }

  const check = async (key: string, manual = false) => {
    request.current = new AbortController()
    const operation = await checkCashoutOperation(
      base,
      key,
      request.current.signal,
      manual
    ).catch(() => undefined)
    if (!live.current) return
    if (operation?.state !== 'succeeded' && operation?.state !== 'failed') {
      return
    }
    remember('')
    if (operation.state === 'failed') {
      setError(t('The cashout request could not be completed.'))
    } else {
      toast.success(t('Cashout updated'))
      props.onRecovered?.(operation.result)
    }
    void client.invalidateQueries({ queryKey: invitationKey })
    props.onRefresh()
  }

  const send = async <T,>(
    path: string,
    body: object,
    schema: z.ZodType<T>,
    options?: { proof?: string; key?: string; temporary?: boolean }
  ): Promise<T | undefined> => {
    if (running.current || unresolved || !live.current) return
    running.current = true
    setBusy(true)
    setError('')
    const key = options?.key ?? nanoid()
    request.current = new AbortController()
    if (!options?.temporary) remember(key)
    try {
      const result = await postCashout(
        path,
        body,
        schema,
        key,
        options?.proof,
        request.current.signal
      )
      if (!options?.temporary) {
        remember('')
        void client.invalidateQueries({ queryKey: invitationKey })
      }
      return live.current ? result : undefined
    } catch (reason) {
      if (!live.current) return
      const status = reason instanceof CashoutError ? reason.status : 0
      if (
        !options?.temporary &&
        (status === 0 ||
          status === 408 ||
          status >= 500 ||
          (reason instanceof CashoutError && reason.code === 'RESULT_UNKNOWN'))
      ) {
        await check(key)
      } else {
        if (!options?.temporary) remember('')
        setError(t(cashoutErrorLabel(reason)))
        if ([401, 403, 404].includes(status)) props.onForbidden()
        if (status === 409) {
          void client.invalidateQueries({ queryKey: invitationKey })
          props.onRefresh()
        }
      }
      return
    } finally {
      running.current = false
      if (live.current) setBusy(false)
    }
  }

  const message = (
    <>
      {error && (
        <p role='alert' className='text-destructive'>
          {error}
        </p>
      )}
      {unresolved && !busy && (
        <div role='alert' className='space-y-2'>
          <p>
            {t(
              'The result is unknown. Check the original operation before continuing. Do not pay again.'
            )}
          </p>
          <Button
            type='button'
            variant='outline'
            onClick={async () => {
              if (running.current) return
              running.current = true
              setBusy(true)
              try {
                await check(unresolved, true)
              } finally {
                running.current = false
                setBusy(false)
              }
            }}
          >
            {t('Check result')}
          </Button>
        </div>
      )}
    </>
  )
  return { send, busy, blocked: busy || Boolean(unresolved), message }
}

export function useHidePrivateView(onHide: () => void) {
  const close = useRef(onHide)
  useEffect(() => {
    close.current = onHide
  }, [onHide])
  useEffect(() => {
    const pageHide = () => close.current()
    const hide = () => {
      if (document.hidden) pageHide()
    }
    document.addEventListener('visibilitychange', hide)
    window.addEventListener('pagehide', pageHide)
    return () => {
      document.removeEventListener('visibilitychange', hide)
      window.removeEventListener('pagehide', pageHide)
    }
  }, [])
}

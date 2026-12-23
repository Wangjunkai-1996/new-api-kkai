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
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import type { SiteConfig } from '@/features/site-config'

import type { SystemStatus } from '../types'

export function AuthModeHeader(props: {
  mode: 'sign-in' | 'sign-up' | 'owner'
  site?: SiteConfig
  status: SystemStatus | null
}) {
  const { t } = useTranslation()
  if (props.mode === 'owner') {
    return (
      <div className='space-y-1.5 text-center'>
        <h2 className='text-2xl font-bold tracking-tight'>
          {t('Reseller management sign in')}
        </h2>
        <p className='text-muted-foreground text-sm'>
          {t('Use your KKAI main-site account to manage this reseller site.')}
        </p>
        <Link
          to='/sign-in'
          search={{ owner_login: false, redirect: undefined }}
          className='text-primary inline-block text-sm font-medium underline underline-offset-4'
        >
          {t('Customer sign in')}
        </Link>
      </div>
    )
  }

  const registering = props.mode === 'sign-up'
  const status = props.status
  const brand = props.site?.site_name || status?.system_name
  const privateSite =
    status?.self_use_mode_enabled ?? status?.data?.self_use_mode_enabled
  const canRegister =
    !privateSite &&
    (status?.register_enabled ?? status?.data?.register_enabled ?? true)

  let title = brand
    ? t('Sign in to the {{brand}} console', { brand })
    : t('Sign in')
  if (registering) {
    title = brand
      ? t('Create a {{brand}} account', { brand })
      : t('Create an account')
  }

  return (
    <div className='space-y-1.5 text-center'>
      <h2 className='text-2xl font-bold tracking-tight wrap-anywhere'>
        {title}
      </h2>
      {props.site?.tenant_id === 0 && !privateSite && (
        <p className='text-muted-foreground text-[13px]'>
          {t(
            'One API for multiple models · Creative tools · Invoices and support'
          )}
        </p>
      )}
      {(canRegister || registering) && (
        <nav className='kkai-auth-modes'>
          {registering ? (
            <Link to='/sign-in'>{t('Sign in')}</Link>
          ) : (
            <span aria-current='page'>{t('Sign in')}</span>
          )}
          {canRegister &&
            (registering ? (
              <span aria-current='page'>{t('Sign up')}</span>
            ) : (
              <Link to='/sign-up'>{t('Sign up')}</Link>
            ))}
        </nav>
      )}
    </div>
  )
}

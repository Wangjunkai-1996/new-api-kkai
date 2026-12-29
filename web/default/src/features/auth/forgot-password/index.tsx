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

import { useSiteConfig } from '@/features/site-config'
import { useStatus } from '@/hooks/use-status'

import { AuthLayout } from '../auth-layout'
import { ForgotPasswordForm } from './components/forgot-password-form'

export function ForgotPassword() {
  const { t } = useTranslation()
  const { status } = useStatus()
  const { data: site } = useSiteConfig()
  const passwordLoginEnabled =
    status?.password_login_enabled ??
    status?.data?.password_login_enabled ??
    true
  const showSignUp =
    passwordLoginEnabled &&
    !status?.self_use_mode_enabled &&
    (status?.register_enabled ?? status?.data?.register_enabled ?? true)
  return (
    <AuthLayout>
      <div className='w-full space-y-8'>
        <div className='space-y-3'>
          <h2 className='text-center text-2xl font-semibold tracking-tight sm:text-left'>
            {t('Forgot password')}
          </h2>
          <p className='text-muted-foreground text-left text-sm sm:text-base'>
            {passwordLoginEnabled
              ? t(
                  'Enter the email linked to your account on this site. An email used as a username may not be linked.'
                )
              : t('Password login has been disabled by administrator')}
          </p>
          <p className='text-muted-foreground text-left text-sm sm:text-base'>
            {showSignUp && t("Don't have an account?")}{' '}
            <Link
              to={showSignUp ? '/sign-up' : '/sign-in'}
              className='hover:text-primary font-medium underline underline-offset-4'
            >
              {showSignUp ? t('Sign up') : t('Sign in')}
            </Link>
            .
          </p>
        </div>

        {passwordLoginEnabled && (
          <>
            <ForgotPasswordForm className='space-y-0' />
            <details className='text-muted-foreground border-t pt-4 text-sm'>
              <summary className='text-foreground cursor-pointer font-medium'>
                {t('No linked email or no message? Get help')}
              </summary>
              <div className='mt-3 space-y-2 leading-relaxed'>
                <p>
                  {t(
                    'Check your spam folder. If you can still sign in, link an email in your profile.'
                  )}
                </p>
                {site?.tenant_id === 0 ? (
                  <p className='text-foreground font-medium'>
                    {t('WeChat')} <span className='select-all'>duomimii_</span>
                  </p>
                ) : (
                  site?.contact && (
                    <p className='text-foreground font-medium wrap-anywhere select-text'>
                      {site.contact}
                    </p>
                  )
                )}
                <p>
                  {t(
                    'For manual recovery, contact site support with your username and request ID if available. Never share passwords, verification codes or reset links.'
                  )}
                </p>
                <Link
                  to='/sign-in'
                  className='text-primary font-medium underline underline-offset-4'
                >
                  {t('Sign in')}
                </Link>
              </div>
            </details>
          </>
        )}
      </div>
    </AuthLayout>
  )
}

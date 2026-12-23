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
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { LanguageSwitcher } from '@/components/language-switcher'
import { ThemeSwitch } from '@/components/theme-switch'
import { Skeleton } from '@/components/ui/skeleton'
import { useSiteConfig } from '@/features/site-config'
import { useSystemConfig } from '@/hooks/use-system-config'
import { cn } from '@/lib/utils'

import '@/styles/auth-cosmic.css'

import { AuthMascot } from './components/auth-mascot'
import { AuthSignalCanvas } from './components/auth-signal-canvas'
import {
  AuthMascotContext,
  useAuthMascot,
  type AuthMascotContextValue,
  type AuthMascotMood,
} from './context/auth-mascot-context'

type AuthLayoutProps = {
  children: React.ReactNode
  registering?: boolean
}

function AuthMascotProvider(props: { children: React.ReactNode }) {
  const [mood, setMood] = useState<AuthMascotMood>('idle')
  const [trackingProgress, setTrackingProgress] = useState(0.5)
  const [shakeKey, setShakeKey] = useState(0)

  const triggerErrorShake = useCallback(() => {
    setMood('error')
    setShakeKey((prev) => prev + 1)
  }, [])

  const value = useMemo<AuthMascotContextValue>(
    () => ({
      mood,
      trackingProgress,
      shakeKey,
      setMood,
      setTrackingProgress,
      triggerErrorShake,
    }),
    [mood, trackingProgress, shakeKey, triggerErrorShake]
  )

  return (
    <AuthMascotContext.Provider value={value}>
      {props.children}
    </AuthMascotContext.Provider>
  )
}

function AuthCabinStage(
  props: AuthLayoutProps & {
    brandName?: string
    isTenant: boolean
  }
) {
  const { shakeKey } = useAuthMascot()
  const cardRef = useRef<HTMLDivElement | null>(null)
  const [shaking, setShaking] = useState(false)
  const [lastShakeKey, setLastShakeKey] = useState(0)

  if (shakeKey > lastShakeKey) {
    setLastShakeKey(shakeKey)
    setShaking(true)
  }

  useEffect(() => {
    const card = cardRef.current
    if (!card) return
    const prefersReducedMotion = window.matchMedia?.(
      '(prefers-reduced-motion: reduce)'
    ).matches
    const finePointer = window.matchMedia?.('(pointer: fine)').matches
    if (prefersReducedMotion || !finePointer) return

    const handleMove = (event: PointerEvent) => {
      const rect = card.getBoundingClientRect()
      const px = (event.clientX - rect.left) / rect.width
      const py = (event.clientY - rect.top) / rect.height
      card.style.setProperty('--mx', `${(px * 100).toFixed(1)}%`)
      card.style.setProperty('--my', `${(py * 100).toFixed(1)}%`)
      const rx = (0.5 - py) * 5.2
      const ry = (px - 0.5) * 6.4
      card.style.transform = `perspective(1200px) rotateX(${rx.toFixed(2)}deg) rotateY(${ry.toFixed(2)}deg)`
    }

    const handleLeave = () => {
      card.style.transform = ''
      card.style.setProperty('--mx', '50%')
      card.style.setProperty('--my', '50%')
    }

    card.addEventListener('pointermove', handleMove)
    card.addEventListener('pointerleave', handleLeave)
    return () => {
      card.removeEventListener('pointermove', handleMove)
      card.removeEventListener('pointerleave', handleLeave)
    }
  }, [])

  return (
    <main className='kkai-auth-stage'>
      <div className='kkai-cabin-wrap'>
        <AuthMascot
          brandName={props.brandName}
          isTenant={props.isTenant}
          registering={props.registering}
        />
        <div
          ref={cardRef}
          onAnimationEnd={(event) => {
            if (event.target === event.currentTarget) setShaking(false)
          }}
          className={cn('kkai-auth-card', shaking && 'kkai-card-shake')}
        >
          {props.children}
        </div>
      </div>
    </main>
  )
}

export function AuthLayout(props: AuthLayoutProps) {
  const { t } = useTranslation()
  const { systemName, logo, loading } = useSystemConfig()
  const site = useSiteConfig()
  const isTenant = (site.data?.tenant_id ?? 0) > 0

  let brandIcon: React.ReactNode
  if (loading) {
    brandIcon = <Skeleton className='h-7 w-7 rounded-full' />
  } else if (isTenant) {
    brandIcon = (
      <img
        src={logo}
        alt={t('Logo')}
        className='h-7 w-7 rounded-full object-cover'
      />
    )
  } else {
    brandIcon = (
      <svg
        width='28'
        height='28'
        viewBox='0 0 36 36'
        fill='none'
        aria-hidden='true'
      >
        <rect width='36' height='36' rx='18' fill='#0a1730' />
        <circle cx='18' cy='7' r='2' fill='#5ce1ff' />
        <rect x='8' y='11' width='20' height='16' rx='7' fill='#e6f1ff' />
        <rect x='11' y='14' width='14' height='10' rx='4.5' fill='#050a18' />
        <circle cx='15' cy='19' r='2' fill='#5ce1ff' />
        <path
          d='M19.5 19.5 Q21.2 17.5 23 19.5'
          stroke='#5ce1ff'
          strokeWidth='1.7'
          strokeLinecap='round'
          fill='none'
        />
      </svg>
    )
  }

  return (
    <AuthMascotProvider>
      <div className='kkai-auth-page'>
        <div className='kkai-auth-backdrop' aria-hidden='true'>
          <AuthSignalCanvas />
          <div className='kkai-auth-vignette' />
        </div>

        <header className='kkai-auth-topbar'>
          <Link to='/' className='kkai-auth-brand-pill'>
            <div className='relative flex h-7 w-7 shrink-0 items-center justify-center'>
              {brandIcon}
            </div>
            {loading ? (
              <Skeleton className='h-5 w-20' />
            ) : (
              <span className='text-sm font-semibold tracking-tight'>
                {systemName}
              </span>
            )}
          </Link>

          <div className='kkai-auth-tools'>
            <LanguageSwitcher />
            <ThemeSwitch />
          </div>
        </header>

        <AuthCabinStage
          brandName={systemName}
          isTenant={isTenant}
          registering={props.registering}
        >
          {props.children}
        </AuthCabinStage>
      </div>
    </AuthMascotProvider>
  )
}

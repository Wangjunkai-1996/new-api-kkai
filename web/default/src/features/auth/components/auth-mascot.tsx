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
import { useTranslation } from 'react-i18next'

import {
  useAuthMascot,
  type AuthMascotMood,
} from '../context/auth-mascot-context'

interface AuthMascotProps {
  brandName?: string
  isTenant?: boolean
  registering?: boolean
}

function getCaption(
  t: TFunction,
  mood: AuthMascotMood,
  isTenant: boolean,
  brand: string
): string {
  switch (mood) {
    case 'typing':
      return t('Watching closely as you type...')
    case 'password':
      return t('Eyes covered, no peeking!')
    case 'peek':
      return t('Just taking one tiny peek!')
    case 'error':
      return t('Hmm, please double-check your details')
    case 'success':
      return t('Verified, taking off to console!')
    case 'wave':
      return t('Welcome! Ready to get started')
    default:
      return isTenant
        ? t('Welcome back')
        : t('Welcome back to {{brand}}', { brand })
  }
}

export function AuthMascot(props: AuthMascotProps) {
  const { t } = useTranslation()
  const { mood, trackingProgress } = useAuthMascot()
  const isTenant = Boolean(props.isTenant)
  const brand = props.brandName?.trim() || 'KKAI'
  const caption = getCaption(
    t,
    props.registering && mood === 'idle' ? 'wave' : mood,
    isTenant,
    brand
  )

  const clamped = Math.min(1, Math.max(0, trackingProgress))
  const headTransform =
    mood === 'typing'
      ? `translate(${(-8 + clamped * 16).toFixed(1)}px, 4px) rotate(${(-11 + clamped * 22).toFixed(1)}deg)`
      : undefined
  const eyesTransform =
    mood === 'typing'
      ? `translate(${(-10 + clamped * 20).toFixed(1)}px, 3px)`
      : undefined

  return (
    <div
      className='kkai-mascot-perch'
      data-mood={mood}
      aria-live='polite'
      aria-atomic='true'
    >
      <div className='kkai-speech-pill'>{caption}</div>
      <div className='kkai-bot-aura' aria-hidden='true' />

      <svg
        className='kkai-bot-svg'
        viewBox='0 0 180 128'
        fill='none'
        aria-hidden='true'
      >
        <defs>
          <linearGradient
            id='kkaiBotHelmet'
            x1='90'
            y1='26'
            x2='90'
            y2='112'
            gradientUnits='userSpaceOnUse'
          >
            <stop offset='0%' stopColor='#ffffff' />
            <stop offset='72%' stopColor='#e3f0fd' />
            <stop offset='100%' stopColor='#bfd7f2' />
          </linearGradient>
          <linearGradient id='kkaiBotPaw' x1='0' y1='0' x2='0' y2='1'>
            <stop offset='0%' stopColor='#ffffff' />
            <stop offset='100%' stopColor='#c9dff6' />
          </linearGradient>
          <filter id='kkaiBotGlow' x='-30%' y='-30%' width='160%' height='160%'>
            <feGaussianBlur stdDeviation='3.2' result='b' />
            <feMerge>
              <feMergeNode in='b' />
              <feMergeNode in='SourceGraphic' />
            </feMerge>
          </filter>
        </defs>

        {/* Celebration Star Sparks */}
        <g className='kkai-sparks-burst'>
          <path
            d='M 30 30 L 33 22 L 36 30 L 44 33 L 36 36 L 33 44 L 30 36 L 22 33 Z'
            fill='#5ce1ff'
            filter='url(#kkaiBotGlow)'
          />
          <path
            d='M 146 24 L 148.5 17 L 151 24 L 158 26.5 L 151 29 L 148.5 36 L 146 29 L 139 26.5 Z'
            fill='#f4c579'
            filter='url(#kkaiBotGlow)'
          />
          <circle
            cx='90'
            cy='4'
            r='3.5'
            fill='#34d399'
            filter='url(#kkaiBotGlow)'
          />
        </g>

        {/* Articulated Head Rig */}
        <g
          className='kkai-bot-head'
          style={headTransform ? { transform: headTransform } : undefined}
        >
          <g className='kkai-bot-antenna'>
            <line
              x1='90'
              y1='14'
              x2='90'
              y2='30'
              stroke='#5ce1ff'
              strokeWidth='4'
              strokeLinecap='round'
            />
            <circle
              className='kkai-antenna-orb'
              cx='90'
              cy='11'
              r='7'
              fill='#5ce1ff'
              filter='url(#kkaiBotGlow)'
            />
          </g>

          <rect x='19' y='54' width='13' height='28' rx='6.5' fill='#2f82ff' />
          <rect x='148' y='54' width='13' height='28' rx='6.5' fill='#2f82ff' />

          <rect
            x='28'
            y='28'
            width='124'
            height='82'
            rx='38'
            fill='url(#kkaiBotHelmet)'
            stroke='#b8d6f5'
            strokeWidth='2'
          />

          <rect
            x='40'
            y='39'
            width='100'
            height='58'
            rx='26'
            fill='#040814'
            stroke='rgba(92,225,255,0.28)'
            strokeWidth='1.4'
          />
          <path
            d='M 56 46 H 104'
            stroke='rgba(255,255,255,0.14)'
            strokeWidth='3'
            strokeLinecap='round'
          />

          {/* Default Idle Face */}
          <g className='kkai-expr-default'>
            <circle
              className='kkai-bot-blink-eye'
              cx='68'
              cy='68'
              r='9'
              fill='#5ce1ff'
              filter='url(#kkaiBotGlow)'
            />
            <circle cx='71' cy='65' r='2.8' fill='#ffffff' />
            <path
              d='M 83 76 Q 90 83 97 76'
              stroke='#5ce1ff'
              strokeWidth='3.2'
              strokeLinecap='round'
              fill='none'
            />
            <path
              d='M 102 69 Q 111 59 120 69'
              stroke='#5ce1ff'
              strokeWidth='4'
              strokeLinecap='round'
              fill='none'
              filter='url(#kkaiBotGlow)'
            />
          </g>

          {/* Typing Tracking Face */}
          <g className='kkai-expr-typing'>
            <g
              className='kkai-bot-eyes-track'
              style={eyesTransform ? { transform: eyesTransform } : undefined}
            >
              <circle
                cx='67'
                cy='69'
                r='9.5'
                fill='#5ce1ff'
                filter='url(#kkaiBotGlow)'
              />
              <circle cx='70' cy='66' r='3' fill='#ffffff' />
              <circle
                cx='113'
                cy='69'
                r='9.5'
                fill='#5ce1ff'
                filter='url(#kkaiBotGlow)'
              />
              <circle cx='116' cy='66' r='3' fill='#ffffff' />
              <ellipse cx='90' cy='81' rx='4.5' ry='3.5' fill='#5ce1ff' />
            </g>
          </g>

          {/* Password Shield Face */}
          <g className='kkai-expr-password'>
            <line
              x1='56'
              y1='68'
              x2='78'
              y2='68'
              stroke='#2f82ff'
              strokeWidth='4'
              strokeLinecap='round'
            />
            <line
              x1='102'
              y1='68'
              x2='124'
              y2='68'
              stroke='#2f82ff'
              strokeWidth='4'
              strokeLinecap='round'
            />
            <path
              d='M 84 80 H 96'
              stroke='#5ce1ff'
              strokeWidth='3'
              strokeLinecap='round'
            />
          </g>

          {/* Cheeky Peek Face */}
          <g className='kkai-expr-peek'>
            <circle
              cx='68'
              cy='70'
              r='11.5'
              fill='#5ce1ff'
              filter='url(#kkaiBotGlow)'
            />
            <circle cx='71' cy='73' r='4' fill='#ffffff' />
            <circle cx='64' cy='66' r='2' fill='#ffffff' />
            <line
              x1='103'
              y1='68'
              x2='123'
              y2='68'
              stroke='#2f82ff'
              strokeWidth='3.6'
              strokeLinecap='round'
            />
            <path
              d='M 84 82 Q 91 86 98 79'
              stroke='#f4c579'
              strokeWidth='3'
              strokeLinecap='round'
              fill='none'
            />
          </g>

          {/* Error Flustered Face */}
          <g className='kkai-expr-error'>
            <path
              d='M 58 60 L 74 68 L 58 76'
              stroke='#ff6b6b'
              strokeWidth='4'
              strokeLinecap='round'
              strokeLinejoin='round'
              fill='none'
              filter='url(#kkaiBotGlow)'
            />
            <path
              d='M 122 60 L 106 68 L 122 76'
              stroke='#ff6b6b'
              strokeWidth='4'
              strokeLinecap='round'
              strokeLinejoin='round'
              fill='none'
              filter='url(#kkaiBotGlow)'
            />
            <path
              d='M 78 83 Q 82 78 86 83 T 94 83 T 102 83'
              stroke='#ff6b6b'
              strokeWidth='3'
              strokeLinecap='round'
              fill='none'
            />
          </g>

          {/* Success Joyful Face */}
          <g className='kkai-expr-success'>
            <ellipse
              cx='53'
              cy='78'
              rx='6'
              ry='3.5'
              fill='#34d399'
              opacity='0.45'
            />
            <ellipse
              cx='127'
              cy='78'
              rx='6'
              ry='3.5'
              fill='#34d399'
              opacity='0.45'
            />
            <path
              d='M 56 71 Q 67 56 78 71'
              stroke='#34d399'
              strokeWidth='4.5'
              strokeLinecap='round'
              fill='none'
              filter='url(#kkaiBotGlow)'
            />
            <path
              d='M 102 71 Q 113 56 124 71'
              stroke='#34d399'
              strokeWidth='4.5'
              strokeLinecap='round'
              fill='none'
              filter='url(#kkaiBotGlow)'
            />
            <path
              d='M 80 78 Q 90 90 100 78'
              stroke='#34d399'
              strokeWidth='3.8'
              strokeLinecap='round'
              fill='none'
            />
          </g>
        </g>

        {/* Paws Resting on Card Rim */}
        <g className='kkai-paw-left'>
          <rect
            x='26'
            y='96'
            width='38'
            height='26'
            rx='13'
            fill='url(#kkaiBotPaw)'
            stroke='#9fc3eb'
            strokeWidth='2'
          />
          <circle cx='45' cy='109' r='5' fill='#5ce1ff' opacity='0.65' />
        </g>
        <g className='kkai-paw-right'>
          <rect
            x='116'
            y='96'
            width='38'
            height='26'
            rx='13'
            fill='url(#kkaiBotPaw)'
            stroke='#9fc3eb'
            strokeWidth='2'
          />
          <circle cx='135' cy='109' r='5' fill='#5ce1ff' opacity='0.65' />
        </g>
      </svg>
    </div>
  )
}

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
import type { ReactNode, PointerEvent } from 'react'

import '@/styles/membership-credential.css'

function highlight(event: PointerEvent<HTMLElement>) {
  if (
    event.pointerType !== 'mouse' ||
    !window.matchMedia('(prefers-reduced-motion: no-preference)').matches
  ) {
    return
  }
  const element = event.currentTarget
  const rect = element.getBoundingClientRect()
  element.style.setProperty(
    '--mx',
    String((event.clientX - rect.left) / rect.width)
  )
  element.style.setProperty(
    '--my',
    String((event.clientY - rect.top) / rect.height)
  )
}

export function AccountVault(props: {
  label: string
  style?: string
  children: ReactNode
  side?: ReactNode
  footer?: ReactNode
}) {
  return (
    <section
      aria-label={props.label}
      data-style={props.style}
      className='account-vault'
      onPointerMove={highlight}
      onPointerLeave={(event) => {
        event.currentTarget.style.removeProperty('--mx')
        event.currentTarget.style.removeProperty('--my')
      }}
    >
      <div className='vault-main'>{props.children}</div>
      {props.side}
      {props.footer && <div className='vault-strip'>{props.footer}</div>}
    </section>
  )
}

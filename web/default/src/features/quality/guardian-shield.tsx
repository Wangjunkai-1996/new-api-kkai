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
import { useState } from 'react'

const threads = Array.from(
  { length: 15 },
  (_, n) =>
    `M-20 ${140 + 6 * n} C 270 ${385 - 5 * n} 448 ${302 - 11 * n} 637 ${176 - 3 * n} S 825 ${67 + 14 * n} 980 ${40 + 4 * n}`
)

export function GuardianShield() {
  const [failed, setFailed] = useState(false)
  if (failed) return null
  const prefix = (import.meta.env.ASSET_PREFIX || '/').replace(/\/$/, '')
  return (
    <>
      <svg
        className='qo-threads'
        viewBox='0 0 900 280'
        preserveAspectRatio='none'
        fill='none'
        aria-hidden='true'
      >
        {threads.map((d) => (
          <path key={d} d={d} />
        ))}
      </svg>
      <div className='qo-art' aria-hidden='true'>
        <div className='qo-guard' aria-hidden='true'>
          <img
            src={`${prefix}/assets/kikai-guardian-v3.png`}
            width={432}
            height={432}
            alt=''
            onError={() => setFailed(true)}
          />
          <span className='gg-glass' />
          <span className='gg-antenna' />
          <svg className='gg-light' viewBox='0 0 480 480'>
            <path
              className='gg-track'
              pathLength='100'
              d='M412 172C474 172 446 207 372 248C258 308 46 356 40 320Q34 298 115 257'
            />
            <path
              className='gg-beam'
              pathLength='100'
              d='M412 172C474 172 446 207 372 248C258 308 46 356 40 320Q34 298 115 257'
            />
            <ellipse
              className='gg-eye'
              cx='188.75'
              cy='232.5'
              rx='6.8'
              ry='9.4'
            />
            <path
              className='gg-star gg-star-a'
              d='M91 125Q92.4 142 106 144Q92 146 91 163Q89.5 146 76 144Q90 142 91 125Z'
            />
            <path
              className='gg-star gg-star-b'
              d='M346 108Q347 131 365 133Q347 135 346 158Q344 135 327 133Q344 131 346 108Z'
            />
            <path
              className='gg-star gg-star-c'
              d='M117 346Q118 357 126 358Q118 359 117 370Q116 359 108 358Q116 357 117 346Z'
            />
          </svg>
          <span className='gg-mark'>
            <svg viewBox='0 0 100 100'>
              <path
                className='gg-tick'
                pathLength='100'
                d='M30 50L44 64L71 36'
                strokeWidth='10'
              />
              <g className='gg-dial' strokeWidth='6'>
                <circle
                  className='gg-face'
                  pathLength='100'
                  cx='50'
                  cy='50'
                  r='25'
                  transform='rotate(-90 50 50)'
                />
                <path className='gg-hand' d='M50 35V50L61 57' />
              </g>
            </svg>
          </span>
        </div>
      </div>
    </>
  )
}

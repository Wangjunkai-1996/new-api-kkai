import type { RefObject } from 'react'
import { useTranslation } from 'react-i18next'

export function CampaignArt(props: { year: number; newYear: boolean }) {
  const { t } = useTranslation()
  const stamp = props.newYear ? t('New Year') : t('Sale')
  return (
    <div className='scene' aria-hidden='true'>
      <svg
        className='art'
        viewBox='0 0 440 176'
        preserveAspectRatio='xMaxYMid slice'
        xmlns='http://www.w3.org/2000/svg'
      >
        <defs>
          <g
            id='wc-burst'
            fill='none'
            stroke='currentColor'
            strokeLinecap='round'
          >
            <g id='wc-petal'>
              <path d='M0 7V19m0 6v29m0 5v4' strokeWidth='1.7' />
              <path d='M2.4 13 7.2 37m1.1 6 .35 1.8' strokeWidth='1.25' />
            </g>
            <g id='wc-four'>
              <use href='#wc-petal' />
              <use href='#wc-petal' transform='rotate(22.5)' />
              <use href='#wc-petal' transform='rotate(45)' />
              <use href='#wc-petal' transform='rotate(67.5)' />
            </g>
            <use href='#wc-four' />
            <use href='#wc-four' transform='rotate(90)' />
            <use href='#wc-four' transform='rotate(180)' />
            <use href='#wc-four' transform='rotate(270)' />
          </g>
          <path id='wc-spark' d='M0-10Q1-1 8 0Q1 1 0 10Q-1 1-8 0Q-1-1 0-10Z' />
        </defs>
        <use
          href='#wc-burst'
          transform='translate(178 34) scale(1.14)'
          color='#cd8535'
          opacity='.67'
        />
        <use
          href='#wc-burst'
          transform='translate(430 128) scale(1.36)'
          color='#fff0bc'
          opacity='.95'
        />
        <use
          href='#wc-burst'
          transform='translate(77 160) scale(.69)'
          color='#fef0c1'
        />
        <g fill='none' stroke='#bd702a' opacity='.46'>
          <path d='M29 182Q131 170 197 127T445 57M43 184Q114 182 205 128T446 63M55 187Q124 183 208 132T445 68' />
          <path d='M280 -7 Q335 10 391 -5M268 -5 Q334 16 398 -3M256 -3 Q332 22 403 -1' />
        </g>
        <g fill='#fff8da'>
          <use href='#wc-spark' transform='translate(107 66) scale(.88)' />
          <use href='#wc-spark' transform='translate(212 124)' />
          <use href='#wc-spark' transform='translate(398 23) scale(.9)' />
          <use href='#wc-spark' transform='translate(142 145) scale(.74)' />
          <use href='#wc-spark' transform='translate(99 94) scale(.43)' />
          <use href='#wc-spark' transform='translate(255 15) scale(.46)' />
        </g>
        <g fill='#c47c2c'>
          <use href='#wc-spark' transform='translate(76 32) scale(.7)' />
          <use href='#wc-spark' transform='translate(120 119) scale(.64)' />
          <use href='#wc-spark' transform='translate(239 33) scale(.55)' />
          <use href='#wc-spark' transform='translate(376 159) scale(.62)' />
        </g>
        <path
          d='M134 92l-4 2-6-8 5-3zM418 40l4 4-7 9-4-3zM154 167l8-6 4 4-8 6zM226 12l-6-7 3-3 6 6z'
          fill='#b55a32'
          opacity='.85'
        />
      </svg>
      <div className='ticket-box'>
        <div className='ticket'>
          <span className='banner-ray' />
          <div className='edition'>
            <strong>{props.year}</strong>
            <svg viewBox='0 0 120 94' fill='none'>
              <g stroke='currentColor' strokeWidth='.9'>
                <path d='M15 14H47M73 14H105M15 79H47M73 79H105' />
              </g>
              <g fill='currentColor'>
                <path d='M60 7Q61 13 68 14Q61 15 60 21Q59 15 52 14Q59 13 60 7M60 73Q61 78 68 79Q61 80 60 85Q59 80 52 79Q59 78 60 73' />
                <circle cx='10' cy='14' r='1.5' />
                <circle cx='110' cy='14' r='1.5' />
                <circle cx='10' cy='79' r='1.5' />
                <circle cx='110' cy='79' r='1.5' />
              </g>
            </svg>
          </div>
          <div className={stamp.length > 3 ? 'stub sideways' : 'stub'}>
            {stamp}
          </div>
        </div>
      </div>
    </div>
  )
}

export function CampaignCoupon({
  year,
  rate,
  saving,
  sceneRef,
}: {
  year: number
  rate: string
  saving: string
  sceneRef: RefObject<HTMLDivElement | null>
}) {
  const { t } = useTranslation()
  return (
    <div
      className='wallet-campaign-layer'
      ref={sceneRef}
      hidden
      aria-hidden='true'
    >
      <div id='wc-spot' />
      <div id='wc-glory'>
        <svg viewBox='-165 -118 330 236' fill='none'>
          <g stroke='#ffd78a' strokeWidth='2' strokeLinecap='round'>
            <path d='M-110 -61l-18 -18m28 10 -9 -22m-28 41 -18 -4M82 -70l10 -18m31 28 14 -15M-71 78l-7 16m-39 -29 -9 10M128 52l18 7M100 67l12 13' />
            <path
              d='M-40 -75l-3 -12m48 172 2 16m35 -179 7 -19M63 80l5 13M-149 19l-11 3'
              opacity='.55'
            />
          </g>
          <g fill='#fff0bd'>
            <use href='#wc-spark' transform='translate(-138 -33) scale(.85)' />
            <use href='#wc-spark' transform='translate(111 -71) scale(.7)' />
            <use href='#wc-spark' transform='translate(79 79) scale(.8)' />
            <use href='#wc-spark' transform='translate(-96 84) scale(.68)' />
            <use href='#wc-spark' transform='translate(-61 -80) scale(.75)' />
            <use href='#wc-spark' transform='translate(150 24) scale(.48)' />
          </g>
        </svg>
      </div>
      <div id='wc-coupon'>
        <div className='foil'>
          <div className='couponValue'>
            <span>{t('Savings on this order')}</span>
            <strong
              id='wc-prize'
              className='number'
              style={{ fontSize: `min(15cqw, ${94 / saving.length}cqw)` }}
            >
              {saving}
            </strong>
          </div>
          <div className='couponStub'>
            <svg viewBox='0 0 58 12' fill='none'>
              <path d='M6 6h13m20 0h13' stroke='currentColor' />
              <use
                href='#wc-spark'
                transform='translate(29 6) scale(.58)'
                fill='currentColor'
              />
            </svg>
            <span>{rate}</span>
            <small>{year}</small>
          </div>
          <span className='ray' />
        </div>
        <svg id='wc-shine' viewBox='-9 -11 18 22' fill='#fffad6'>
          <use href='#wc-spark' />
        </svg>
      </div>
    </div>
  )
}

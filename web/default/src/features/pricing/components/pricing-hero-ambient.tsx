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
import { useEffect, useRef } from 'react'

type Particle = {
  x: number
  y: number
  vx: number
  vy: number
  r: number
  rgb: string
  a: number
}

export function PricingHeroAmbient() {
  const containerRef = useRef<HTMLDivElement>(null)
  const canvasRef = useRef<HTMLCanvasElement>(null)

  useEffect(() => {
    const canvas = canvasRef.current
    const container = containerRef.current
    if (!canvas || !container) return
    if (
      typeof window === 'undefined' ||
      window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
    ) {
      return
    }
    const ctx = canvas.getContext('2d')
    if (!ctx) return

    let width = 0
    let height = 0
    let particles: Particle[] = []
    let frameId = 0
    let visible = true

    const buildParticles = () => {
      const dpr = Math.min(window.devicePixelRatio || 1, 2)
      width = canvas.clientWidth
      height = canvas.clientHeight
      if (width <= 0 || height <= 0) return
      canvas.width = Math.round(width * dpr)
      canvas.height = Math.round(height * dpr)
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0)

      const count = width < 640 ? 40 : 84
      particles = Array.from({ length: count }, () => {
        const tint = Math.random()
        let rgb = '47, 130, 255'
        if (tint > 0.76) {
          rgb = '233, 201, 131'
        } else if (tint > 0.38) {
          rgb = '92, 225, 255'
        }
        return {
          x: Math.random() * width,
          y: Math.random() * height,
          vx: (Math.random() - 0.5) * 0.24,
          vy: (Math.random() - 0.5) * 0.16,
          r: 0.8 + Math.random() * 1.4,
          rgb,
          a: 0.32 + Math.random() * 0.5,
        }
      })
    }

    const renderFrame = () => {
      if (!visible) return
      ctx.clearRect(0, 0, width, height)
      for (const p of particles) {
        p.x += p.vx
        p.y += p.vy
        if (p.x < 0) p.x = width
        if (p.x > width) p.x = 0
        if (p.y < 0) p.y = height
        if (p.y > height) p.y = 0
        ctx.beginPath()
        ctx.arc(p.x, p.y, p.r, 0, Math.PI * 2)
        ctx.fillStyle = `rgba(${p.rgb}, ${p.a})`
        ctx.fill()
      }
      frameId = window.requestAnimationFrame(renderFrame)
    }

    buildParticles()
    frameId = window.requestAnimationFrame(renderFrame)

    const onResize = () => buildParticles()
    window.addEventListener('resize', onResize)

    let observer: IntersectionObserver | null = null
    if (typeof IntersectionObserver !== 'undefined') {
      observer = new IntersectionObserver((entries) => {
        const nextVisible = entries.some((entry) => entry.isIntersecting)
        if (nextVisible === visible) return
        visible = nextVisible
        if (visible) {
          frameId = window.requestAnimationFrame(renderFrame)
        } else {
          window.cancelAnimationFrame(frameId)
        }
      })
      observer.observe(container)
    }

    return () => {
      window.cancelAnimationFrame(frameId)
      window.removeEventListener('resize', onResize)
      observer?.disconnect()
    }
  }, [])

  return (
    <div
      ref={containerRef}
      aria-hidden='true'
      className='kkai-pricing-hero-backdrop'
    >
      <div className='kkai-pricing-grid-lines' />
      <canvas ref={canvasRef} className='kkai-pricing-canvas' />
    </div>
  )
}

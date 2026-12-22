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

interface SignalPoint {
  rx: number
  ry: number
  seed: number
  tone: number
  size: number
}

const COLOR_BLUE = { r: 47, g: 130, b: 255 }
const COLOR_RED = { r: 234, g: 67, b: 53 }
const COLOR_GOLD = { r: 255, g: 207, b: 3 }

function clamp(v: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, v))
}

function lerp(a: number, b: number, t: number): number {
  return a + (b - a) * t
}

function smoothstep(edge0: number, edge1: number, x: number): number {
  const t = clamp((x - edge0) / (edge1 - edge0), 0, 1)
  return t * t * (3 - 2 * t)
}

function createSeededRandom(seed: number): () => number {
  let state = seed
  return () => {
    state += 1831565813
    let x = Math.imul(state ^ (state >>> 15), state | 1)
    x ^= x + Math.imul(x ^ (x >>> 7), x | 61)
    return ((x ^ (x >>> 14)) >>> 0) / 4294967296
  }
}

function mixSignalColor(tone: number, alpha: number): string {
  const c =
    tone < 0.78
      ? {
          r: Math.round(lerp(COLOR_BLUE.r, COLOR_RED.r, tone / 0.78)),
          g: Math.round(lerp(COLOR_BLUE.g, COLOR_RED.g, tone / 0.78)),
          b: Math.round(lerp(COLOR_BLUE.b, COLOR_RED.b, tone / 0.78)),
        }
      : {
          r: Math.round(lerp(COLOR_RED.r, COLOR_GOLD.r, (tone - 0.78) / 0.22)),
          g: Math.round(lerp(COLOR_RED.g, COLOR_GOLD.g, (tone - 0.78) / 0.22)),
          b: Math.round(lerp(COLOR_RED.b, COLOR_GOLD.b, (tone - 0.78) / 0.22)),
        }
  return `rgba(${c.r},${c.g},${c.b},${alpha})`
}

export function AuthSignalCanvas() {
  const canvasRef = useRef<HTMLCanvasElement>(null)

  useEffect(() => {
    const canvas = canvasRef.current
    if (!canvas) return
    const ctx = canvas.getContext('2d', { alpha: true })
    if (!ctx) return

    const reducedMotion = window.matchMedia(
      '(prefers-reduced-motion: reduce)'
    ).matches
    let width = 0
    let height = 0
    let centerX = 0
    let centerY = 0
    let scale = 1
    let points: SignalPoint[] = []
    let frameId = 0
    let isVisible = true
    const pointer = { active: false, x: 0, y: 0 }
    const smoothed = { x: 0, y: 0 }

    const buildField = () => {
      const dpr = Math.min(window.devicePixelRatio || 1, 1.25)
      width = canvas.clientWidth
      height = canvas.clientHeight
      centerX = width * 0.5
      centerY = height * 0.5
      scale = Math.min(width, height) * 0.74
      canvas.width = Math.max(1, Math.floor(width * dpr))
      canvas.height = Math.max(1, Math.floor(height * dpr))
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0)

      const rand = createSeededRandom(1024)
      let count = 1200
      if (reducedMotion) {
        count = 260
      } else if (width < 700) {
        count = 540
      }
      points = Array.from({ length: count }, () => {
        const angle = rand() * Math.PI * 2
        const radius = 0.08 + Math.pow(rand(), 0.7) * 1.22
        return {
          rx: Math.cos(angle) * radius,
          ry: Math.sin(angle) * radius,
          seed: rand(),
          tone: rand(),
          size: 0.58 + rand() * 0.54,
        }
      })
    }

    const renderFrame = (now: number) => {
      const t = now * 0.001
      const targetX = pointer.active
        ? (pointer.x - centerX) / scale
        : Math.sin(t * 0.26) * 0.34
      const targetY = pointer.active
        ? (pointer.y - centerY) / scale
        : Math.cos(t * 0.21) * 0.2
      const easing = pointer.active ? 0.08 : 0.018
      smoothed.x += (clamp(targetX, -1.1, 1.1) - smoothed.x) * easing
      smoothed.y += (clamp(targetY, -1, 1) - smoothed.y) * easing

      ctx.clearRect(0, 0, width, height)
      ctx.globalCompositeOperation = 'screen'

      const glowX = centerX + smoothed.x * scale
      const glowY = centerY + smoothed.y * scale
      const glowRadius = scale * 0.32
      const gradient = ctx.createRadialGradient(
        glowX,
        glowY,
        0,
        glowX,
        glowY,
        glowRadius
      )
      gradient.addColorStop(
        0,
        `rgba(66,133,244,${pointer.active ? 0.085 : 0.04})`
      )
      gradient.addColorStop(
        0.5,
        `rgba(234,67,53,${pointer.active ? 0.045 : 0.02})`
      )
      gradient.addColorStop(1, 'rgba(0,0,0,0)')
      ctx.fillStyle = gradient
      ctx.fillRect(
        glowX - glowRadius,
        glowY - glowRadius,
        glowRadius * 2,
        glowRadius * 2
      )

      ctx.lineCap = 'round'
      for (const point of points) {
        const dx = point.rx - smoothed.x
        const dy = point.ry - smoothed.y
        const dist = Math.hypot(dx, dy)
        const angle = Math.atan2(dy, dx)
        const normalized = clamp(dist / 0.55, 0, 1.35)
        const sphere = Math.sqrt(Math.max(0, 1 - clamp(normalized, 0, 1) ** 2))
        const wave =
          (Math.sin(dist * 10.8 - t * 1.15 + point.seed * 6) + 1) * 0.5
        const near = pointer.active
          ? 1 - smoothstep(0.86, 1.24, normalized)
          : 0.25
        const energy = clamp(0.16 + wave * 0.34 + near * sphere * 0.92, 0, 1.25)

        const push = near * sphere * 0.08
        const px = centerX + (point.rx + Math.cos(angle) * push) * scale
        const py = centerY + (point.ry + Math.sin(angle) * push) * scale
        if (px < -24 || px > width + 24 || py < -24 || py > height + 24) {
          continue
        }

        const len = (2.8 + energy * 9.5) * point.size
        const rot = angle + (1 - near) * 0.9
        ctx.strokeStyle = mixSignalColor(
          point.tone,
          clamp(0.09 + energy * 0.44, 0.08, 0.66)
        )
        ctx.lineWidth = 0.8 + energy * 0.55
        ctx.beginPath()
        ctx.moveTo(
          px - Math.cos(rot) * len * 0.5,
          py - Math.sin(rot) * len * 0.5
        )
        ctx.lineTo(
          px + Math.cos(rot) * len * 0.5,
          py + Math.sin(rot) * len * 0.5
        )
        ctx.stroke()
      }

      ctx.globalCompositeOperation = 'source-over'
    }

    const tick = (now: number) => {
      if (isVisible) {
        renderFrame(now)
      }
      if (!reducedMotion) {
        frameId = requestAnimationFrame(tick)
      }
    }

    const onPointerMove = (event: PointerEvent) => {
      const rect = canvas.getBoundingClientRect()
      pointer.x = event.clientX - rect.left
      pointer.y = event.clientY - rect.top
      pointer.active = true
    }

    const onPointerLeave = () => {
      pointer.active = false
    }

    const observer = new IntersectionObserver(
      ([entry]) => {
        isVisible = entry?.isIntersecting ?? true
      },
      { threshold: 0 }
    )
    observer.observe(canvas)

    window.addEventListener('pointermove', onPointerMove, { passive: true })
    window.addEventListener('pointerleave', onPointerLeave)
    window.addEventListener('resize', buildField)

    buildField()
    renderFrame(performance.now())
    if (!reducedMotion) {
      frameId = requestAnimationFrame(tick)
    }

    return () => {
      cancelAnimationFrame(frameId)
      observer.disconnect()
      window.removeEventListener('pointermove', onPointerMove)
      window.removeEventListener('pointerleave', onPointerLeave)
      window.removeEventListener('resize', buildField)
    }
  }, [])

  return (
    <canvas ref={canvasRef} className='kkai-auth-canvas' aria-hidden='true' />
  )
}

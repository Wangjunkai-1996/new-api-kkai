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

// The state-specific geometry and exposures match the Image Studio v3 motion study.
const layers = [
  { shift: 0.14, offset: -0.02, spread: 0.68, alpha: 0.52, rows: 27 },
  { shift: -0.045, offset: 0.0, spread: 1.08, alpha: 0.92, rows: 59 },
  { shift: -0.24, offset: 0.18, spread: 0.93, alpha: 0.95, rows: 36 },
]

// spread controls the distance between contours; heat mixes the copper emulsion.
const moods = {
  submitting: { duration: 760, spread: 0.78, drop: 0, heat: 0, opacity: 1 },
  generating: { duration: 430, spread: 1, drop: 0, heat: 0, opacity: 1 },
  developing: { duration: 1250, spread: 0.005, drop: 0, heat: 0, opacity: 0 },
  error: { duration: 310, spread: 0.32, drop: 0.13, heat: 0.86, opacity: 0.85 },
  checking: { duration: 0, spread: 0.42, drop: 0.09, heat: 0, opacity: 0.73 },
  'preview-error': {
    duration: 0,
    spread: 0.42,
    drop: 0.09,
    heat: 0.4,
    opacity: 0.76,
  },
}

const cold = [
  '#20253e',
  '#246477',
  '#87e6ef',
  '#6664b9',
  '#8e75d4',
  '#d2bdff',
  '#584d8c',
]
const hot = [
  '#34202a',
  '#65404e',
  '#c18679',
  '#673c41',
  '#9c6156',
  '#e3b299',
  '#7b4c48',
]
const coolGlint = [
  'rgba(255,215,155,0)',
  '#d89286',
  '#ffe8c8',
  '#fff6db',
  '#fbbb8f',
  'rgba(255,215,155,0)',
]
const hotGlint = [
  'rgba(255,170,135,0)',
  '#9f675c',
  '#d99d81',
  '#e8b196',
  '#b07465',
  'rgba(255,170,135,0)',
]

export type ImageLightFieldState = keyof typeof moods

export function mountImageLightField(
  canvas: HTMLCanvasElement,
  ctx: CanvasRenderingContext2D
) {
  const page = canvas.ownerDocument
  const { sin, cos, exp, PI } = Math
  const samples = 100
  const sheet = new Float32Array(samples + 1)
  const backEdge = new Float32Array(samples + 1)
  const previous = new Float32Array(samples + 1)
  const x = Float32Array.from(
    { length: samples + 1 },
    (_, i) => -30 + (1060 * i) / samples
  )
  const width = 1000
  const height = 562.5
  let frame = 0
  let lastFrame = 0
  let phase = 0
  let elapsed = 0
  let state: ImageLightFieldState = 'generating'
  let reduced = false
  let visible = false
  let disposed = false
  let initialSpread = 1
  let initialHeat = 0
  let initialDrop = 0
  let initialOpacity = 1
  let spread = 1
  let heat = 0
  let drop = 0
  let opacity = 1

  function gradient(
    colors: readonly string[],
    stops: readonly number[],
    begin = 0,
    end = width
  ) {
    const ramp = ctx.createLinearGradient(begin, 0, end, 0)
    stops.forEach((stop, i) => ramp.addColorStop(stop, colors[i]))
    return ramp
  }

  function path(points: Float32Array) {
    ctx.beginPath()
    ctx.moveTo(x[0], points[0])
    for (let i = 1; i <= samples; i++) ctx.lineTo(x[i], points[i])
  }

  function stroke(paint: CanvasGradient, alpha: number, weight: number) {
    ctx.globalAlpha = Math.min(1, Math.max(0, opacity * alpha))
    ctx.strokeStyle = paint
    ctx.lineWidth = weight
    ctx.stroke()
  }

  function field() {
    ctx.setTransform(canvas.width / width, 0, 0, canvas.height / height, 0, 0)
    ctx.clearRect(0, 0, width, height)
    if (!canvas.width || !canvas.height || opacity < 0.009) return
    const base = ctx.createLinearGradient(0, 0, width * 0.22, height)
    base.addColorStop(0, '#111422')
    base.addColorStop(0.52, '#23203d')
    base.addColorStop(0.87, '#141c32')
    base.addColorStop(1, '#111422')
    ctx.globalAlpha = opacity
    ctx.fillStyle = base
    ctx.fillRect(0, 0, width, height)
    if (heat) {
      ctx.globalAlpha = heat * opacity * 0.69
      ctx.fillStyle = '#341e27'
      ctx.fillRect(0, 0, width, height)
    }

    // A broad reflected pool gives the leading fold more depth in the dark.
    const pool = ctx.createRadialGradient(
      width * 0.63,
      height * 0.47,
      0,
      width * 0.63,
      height * 0.47,
      height * 0.7
    )
    pool.addColorStop(0, 'rgba(107,83,151,.24)')
    pool.addColorStop(0.58, 'rgba(75,61,125,.09)')
    pool.addColorStop(1, 'rgba(58,51,101,0)')
    ctx.fillStyle = pool
    ctx.globalAlpha = opacity * (1 - heat)
    ctx.fillRect(0, 0, width, height)
    const stops = [0, 0.12, 0.245, 0.4, 0.61, 0.79, 1]
    const contour = gradient(cold, stops)
    const copper = gradient(hot, stops)
    const track = 0.54 + 0.14 * sin(phase * 0.56 + 0.17)
    const glintStops = [0, 0.18, 0.45, 0.54, 0.73, 1]
    const glint = gradient(
      coolGlint,
      glintStops,
      (track - 0.2) * width,
      (track + 0.2) * width
    )
    const ember = gradient(
      hotGlint,
      glintStops,
      (track - 0.2) * width,
      (track + 0.2) * width
    )
    const drift = sin(phase * 0.5)
    const tide = sin(phase * 0.31 + 0.55)

    for (const [layerIndex, layer] of layers.entries()) {
      // The leading edge is a long asymmetric swell. Interior contours fan out
      // from its turnover and overlap as the surface folds back on itself.
      for (let row = 0; row <= layer.rows; row++) {
        const v = 1 - row / layer.rows
        for (let i = 0; i <= samples; i++) {
          const u = x[i] / width
          const t = u + layer.shift + v * (0.12 + 0.055 * sin(u * 6 + tide))
          const ridge =
            0.068 * sin(t * 7.9 - 0.9 + drift * 0.48) +
            0.04 * sin(t * 14 + 0.7 - tide * 0.67) -
            0.229 * exp(-(((t - 0.67 - drift * 0.068) / 0.155) ** 2))
          const breadth =
            layer.spread *
            (0.13 +
              0.072 * sin(u * 7.8 + drift * 0.43) +
              0.047 * cos(u * 15 - v * 3.2 + tide * 0.63))
          const ruffle =
            0.012 * sin(t * 31 + 2.4 * v - phase * 0.3) * sin(v * PI)
          sheet[i] =
            height *
            (0.49 +
              drop +
              spread * (0.026 + layer.offset + ridge + breadth * v + ruffle))
        }
        if (!row) {
          backEdge.set(sheet)
        } else {
          path(sheet)
          for (let i = samples; i >= 0; i--) ctx.lineTo(x[i], previous[i])
          ctx.closePath()
          const facet = 0.5 + 0.5 * cos(v * 8.3 + layerIndex * 1.4)
          ctx.globalAlpha = opacity * layer.alpha * (0.175 + 0.31 * facet)
          ctx.fillStyle = contour
          ctx.fill()
          if (heat) {
            ctx.globalAlpha = heat * opacity * layer.alpha * 0.9
            ctx.fillStyle = copper
            ctx.fill()
          }
        }
        path(sheet)
        const thread = 0.16 + 0.33 * (0.5 + 0.5 * sin(v * 28 + layerIndex))
        stroke(contour, (1 - heat) * layer.alpha * thread, 0.63)
        if (heat) stroke(copper, heat * layer.alpha * thread, 0.7)
        previous.set(sheet)
      }

      path(sheet)
      stroke(contour, (1 - heat) * layer.alpha * 0.91, 1.15)
      if (heat) stroke(copper, heat * layer.alpha * 0.74, 1.15)
      if (layerIndex === 1) {
        for (const [size, power] of [
          [22, 0.04],
          [12, 0.09],
          [5.4, 0.2],
          [2.1, 0.66],
          [0.98, 1],
        ]) {
          stroke(glint, (1 - heat) * power, size)
          if (heat) stroke(ember, heat * power, size)
        }
      }
      path(backEdge)
      stroke(contour, 0.18 * (1 - heat), 0.8)
    }
    ctx.globalAlpha = 1
  }

  function render(now: number) {
    frame = 0
    if (disposed || !visible || page.hidden) return
    let moving = true
    if (!lastFrame || now - lastFrame >= 1000 / 28) {
      const dt = lastFrame ? now - lastFrame : 0
      elapsed += dt
      if (!reduced) phase += Math.min(dt, 75) / 1000
      const target = moods[state]
      const fraction =
        reduced || !target.duration ? 1 : Math.min(1, elapsed / target.duration)
      const ease = 1 - (1 - fraction) ** 3
      spread = initialSpread + (target.spread - initialSpread) * ease
      heat = initialHeat + (target.heat - initialHeat) * ease
      drop = initialDrop + (target.drop - initialDrop) * ease
      const fade = state === 'developing' ? fraction ** 2 : ease
      opacity = initialOpacity + (target.opacity - initialOpacity) * fade
      field()
      lastFrame = now
      moving = state === 'generating' || fraction < 1
    }
    if (moving && !reduced) frame = requestAnimationFrame(render)
  }

  function refresh() {
    cancelAnimationFrame(frame)
    lastFrame = 0
    if (!disposed && visible && !page.hidden) {
      frame = requestAnimationFrame(render)
    }
  }

  const sizeObserver = new ResizeObserver(([entry]) => {
    const rect = entry.contentRect
    const scale = Math.min(
      devicePixelRatio || 1,
      1.5,
      1200 / Math.max(1, rect.width)
    )
    canvas.width = Math.round(rect.width * scale)
    canvas.height = Math.round(rect.height * scale)
    refresh()
  })
  const visibilityObserver = new IntersectionObserver(([entry]) => {
    visible = entry.isIntersecting
    refresh()
  })
  sizeObserver.observe(canvas)
  visibilityObserver.observe(canvas)
  page.addEventListener('visibilitychange', refresh)

  return {
    update(next: ImageLightFieldState, prefersStill: boolean) {
      if (state !== next) {
        initialSpread = next === 'submitting' ? 0.025 : spread
        initialHeat = next === 'submitting' ? 0 : heat
        initialDrop = next === 'submitting' ? 0 : drop
        initialOpacity = Math.max(0.1, opacity)
        elapsed = 0
        state = next
      }
      reduced = prefersStill
      refresh()
    },
    destroy() {
      disposed = true
      cancelAnimationFrame(frame)
      sizeObserver.disconnect()
      visibilityObserver.disconnect()
      page.removeEventListener('visibilitychange', refresh)
    },
  }
}

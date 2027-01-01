const pop = 560
const flight = 390
const count = 432

// Digit strips overlay the signed values. Neither the dialog nor the order
// reads from an animation frame.
function roll(node: HTMLElement, animations: Animation[]) {
  const strip = document.createElement('span')
  strip.className = 'roll-track'
  strip.setAttribute('aria-hidden', 'true')
  const text = node.textContent ?? ''
  const digits = text.replaceAll(/[^0-9]/g, '').length
  let index = 0
  for (const char of text) {
    const slot = document.createElement('span')
    strip.append(slot)
    if (!/[0-9]/.test(char)) {
      slot.className = 'roll-fixed'
      slot.dataset.char = char
      continue
    }
    slot.className = 'roll-slot'
    const stack = document.createElement('span')
    stack.className = 'roll-stack'
    for (let n = 0; n < 2; n++) {
      const digit = document.createElement('b')
      digit.dataset.char = char
      stack.append(digit)
    }
    slot.append(stack)
    animations.push(
      stack.animate(
        [{ transform: 'translateY(0)' }, { transform: 'translateY(-50%)' }],
        {
          duration: count - 120,
          delay: (120 * index++) / Math.max(1, digits - 1),
          easing: 'cubic-bezier(.22,.71,.32,1)',
          fill: 'forwards',
        }
      )
    )
  }
  node.append(strip)
  animations.push(
    strip.animate([{ opacity: 1 }, { opacity: 1 }], count),
    node.animate([{ color: 'transparent' }, { color: 'transparent' }], count)
  )
  return strip
}

export function playCampaignCoupon(scene: HTMLDivElement, panel: HTMLElement) {
  const ticket = scene.querySelector<HTMLElement>('#wc-coupon')
  const row = panel.querySelector<HTMLElement>('.discount')
  const saving = panel.querySelector<HTMLElement>('.wc-saving')
  const credit = panel.querySelector<HTMLElement>('.wc-credits')
  if (
    !ticket ||
    !row ||
    !saving ||
    !credit ||
    !ticket.animate ||
    document.hidden
  ) {
    return
  }
  const motion = matchMedia('(prefers-reduced-motion: reduce)')
  const view = window.visualViewport
  const height = view?.height ?? innerHeight
  const x = (view?.offsetLeft ?? 0) + (view?.width ?? innerWidth) / 2
  const y = (view?.offsetTop ?? 0) + height / 2
  const animations: Animation[] = []
  let frame = 0
  let timer = 0
  const strips: HTMLElement[] = []
  function finish() {
    cancelAnimationFrame(frame)
    clearTimeout(timer)
    for (const effect of animations) effect.cancel()
    for (const strip of strips) strip.remove()
    scene.hidden = true
    motion.removeEventListener('change', finish)
    document.removeEventListener('visibilitychange', finish)
    window.removeEventListener('resize', finish)
  }
  const pulse = () =>
    animations.push(
      row.animate(
        [
          { backgroundColor: 'var(--wc-selected)' },
          { backgroundColor: 'var(--wc-sale)' },
        ],
        { duration: 350 }
      )
    )
  const target = saving.getBoundingClientRect()
  const offscreen =
    target.top < (view?.offsetTop ?? 0) ||
    target.bottom > height + (view?.offsetTop ?? 0)
  if (
    motion.matches ||
    height < 245 ||
    (offscreen && document.activeElement?.tagName === 'INPUT')
  ) {
    pulse()
    return finish
  }
  motion.addEventListener('change', finish)
  document.addEventListener('visibilitychange', finish)
  window.addEventListener('resize', finish)
  scene.style.setProperty('--x', `${x}px`)
  scene.style.setProperty('--y', `${y}px`)
  scene.hidden = false
  if (offscreen) {
    saving.scrollIntoView?.({ block: 'nearest', behavior: 'smooth' })
  }
  for (const selector of ['#wc-spot', '#wc-glory', '#wc-shine']) {
    const element = scene.querySelector(selector)
    if (element) {
      animations.push(
        element.animate(
          [
            { opacity: 0, scale: selector === '#wc-spot' ? '1' : '.74' },
            { opacity: 1, offset: 0.26 },
            { opacity: 0.94, offset: 0.64 },
            { opacity: 0, scale: selector === '#wc-spot' ? '1' : '1.04' },
          ],
          selector === '#wc-spot' ? 875 : 645
        )
      )
    }
  }
  const started = performance.now()
  const fly = (now: number) => {
    const elapsed = now - started
    if (elapsed >= pop + flight) {
      scene.hidden = true
      pulse()
      strips.push(roll(credit, animations), roll(saving, animations))
      animations.push(
        credit.animate(
          [
            { transform: 'scale(1)' },
            { transform: 'scale(1.055)', offset: 0.21 },
            { transform: 'scale(1)' },
          ],
          count
        )
      )
      timer = window.setTimeout(finish, count + 100)
      return
    }
    if (elapsed >= pop) {
      const rect = saving.getBoundingClientRect()
      const t = (elapsed - pop) / flight
      const k = t * t * (3 - 2 * t)
      const lift = 4 * k * (1 - k)
      const dx = rect.left + rect.width / 2 - x
      const dy = rect.top + rect.height / 2 - y
      const arc = Math.min(75, Math.max(32, Math.hypot(dx, dy) * 0.22))
      ticket.style.transform = `translate(${
        k * dx - (innerWidth < 660 ? 38 : 0) * lift
      }px,${k * dy - arc * lift}px) rotate(${-7 * lift}deg) scale(${
        1 - 0.88 * k
      })`
      ticket.style.opacity = String(1 - k ** 5)
    }
    frame = requestAnimationFrame(fly)
  }
  ticket.style.cssText = ''
  animations.push(
    ticket.animate(
      [
        { opacity: 0, transform: 'translateY(20px) rotate(-9deg) scale(.53)' },
        {
          opacity: 1,
          transform: 'translateY(-4px) rotate(1deg) scale(1.04)',
          offset: 0.31,
        },
        { opacity: 1, transform: 'scale(1)', offset: 0.58 },
        { opacity: 1, transform: 'scale(1)' },
      ],
      { duration: pop, easing: 'cubic-bezier(.21,.74,.32,1)' }
    )
  )
  frame = requestAnimationFrame(fly)
  return finish
}

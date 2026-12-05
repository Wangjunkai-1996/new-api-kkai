const byId = id => document.getElementById(id)
const stage = byId('stage')
const action = byId('action')
const resultImage = byId('result-image')
const systemMotion = matchMedia('(prefers-reduced-motion: reduce)')
const scenes = {
  submitting: { step: 'submit', title: '正在提交创作', description: '正在发送提示词和画面设置。' },
  generating: { step: 'wait', title: '正在生成画面', description: '等待模型返回本次创作。' },
  developing: { step: 'print', title: '正在显影', description: '图片已返回。', button: '直接看原图' },
  success: { step: 'print', title: '作品已就绪', description: '1 张图片 · 16:9 横幅' },
  error: { step: 'wait', title: '模型暂时繁忙', description: '本次生成失败。提示词和设置已保留。', button: '用原设置重试' },
  checking: { step: 'wait', title: '结果待确认', description: '还没收到最终状态，可以查询这次任务。', button: '查询状态' },
  'preview-error': { step: 'print', title: '预览加载失败', description: '生成已完成，可以重新载入原图。', button: '重新加载预览' },
}
let revision = 0
let timer
let playback
let startedAt = performance.now()
let reduced = systemMotion.matches
function setReduced(value) {
  reduced = value
  document.body.classList.toggle('reduced', value)
  byId('reduce').setAttribute('aria-pressed', String(value))
  const state = stage.dataset.state
  if (value && state === 'developing') {
    clearTimeout(timer)
    render('success')
  } else {
    window.setVeilMotion?.(state === 'developing' ? 'success' : state, value)
  }
}
function interrupt() {
  revision++
  clearTimeout(timer)
  clearTimeout(playback)
}
function updateClock() {
  const seconds = Math.floor((performance.now() - startedAt) / 1000)
  byId('elapsed').textContent = [Math.floor(seconds / 60), seconds % 60].map(n => String(n).padStart(2, '0')).join(':')
}
function render(scene) {
  const copy = scenes[scene]
  const finishingPrint = stage.dataset.state === 'developing' && scene === 'success'
  const restoreFocus = document.activeElement === action && !copy.button
  stage.dataset.state = scene
  byId('stage-title').textContent = copy.title
  byId('stage-description').textContent = copy.description
  action.disabled = false
  action.hidden = !copy.button
  action.textContent = copy.button || ''
  resultImage.setAttribute('aria-hidden', String(!['developing','success'].includes(scene)))
  document.querySelectorAll('[data-scene]').forEach(button => {
    const selected = scene === 'developing' ? 'success' : scene
    button.setAttribute('aria-pressed', String(button.dataset.scene === selected))
  })
  let passed = true
  document.querySelectorAll('[data-step]').forEach(item => {
    const current = item.dataset.step === copy.step
    if (current) passed = false
    item.classList.toggle('done', passed)
    if (current) item.setAttribute('aria-current', 'step')
    else item.removeAttribute('aria-current')
  })
  byId('extra-scene').value = ['checking','submitting','preview-error'].includes(scene) ? scene : ''
  if (!finishingPrint || reduced) window.setVeilMotion?.(scene === 'developing' ? 'success' : scene, reduced)
  byId('announcement').textContent = copy.title + '。' + copy.description
  if (restoreFocus) byId('replay').focus({ preventScroll: true })
}
async function showPrint() {
  const current = revision
  try {
    await resultImage.decode()
  } catch {
    if (revision === current) render('preview-error')
    return
  }
  if (revision !== current) return
  updateClock()
  if (reduced) {
    render('success')
    return
  }
  render('developing')
  const exposure = resultImage.getAnimations().find(animation => animation.animationName === 'color-print')
  if (exposure) {
    try {
      await exposure.finished
    } catch {
      return // A different scene or the reduce-motion control cancelled this exposure.
    }
  }
  if (current === revision && stage.dataset.state === 'developing') render('success')
}
function selectScene(scene) {
  interrupt()
  if (scene === 'success' || scene === 'developing') {
    if (!reduced && ['success', 'developing'].includes(stage.dataset.state)) {
      render('generating')
      window.setVeilMotion?.('generating', false, true)
      // Commit the starting frame so repeated clicks always create a fresh CSS animation.
      resultImage.getAnimations()
    }
    void showPrint()
    return
  }
  startedAt = performance.now()
  updateClock()
  render(scene)
}
function play() {
  interrupt()
  startedAt = performance.now()
  updateClock()
  render('submitting')
  timer = setTimeout(() => render('generating'), 830)
  // Only the local storyboard schedules a model reply. The reveal waits for decode.
  playback = setTimeout(showPrint, 5100)
}
function openImage(title, src, alt) {
  byId('viewer-title').textContent = title
  byId('view-image').src = src
  byId('view-image').alt = alt
  byId('viewer').showModal()
}
byId('previous').addEventListener('click', () =>
  openImage('上一张作品 · 截图局部', 'previous.webp', 'AI 术语说人话，手绘知识海报')
)
byId('dismiss').addEventListener('click', () => byId('viewer').close())
byId('viewer').addEventListener('click', event => {
  if (event.target !== byId('viewer')) return
  const bounds = byId('viewer').getBoundingClientRect()
  if (event.clientX < bounds.left || event.clientX > bounds.right || event.clientY < bounds.top || event.clientY > bounds.bottom) byId('viewer').close()
})
document.querySelectorAll('[data-scene]').forEach(button =>
  button.addEventListener('click', () => selectScene(button.dataset.scene))
)
byId('extra-scene').addEventListener('change', event => selectScene(event.target.value || 'generating'))
byId('replay').addEventListener('click', () => selectScene(stage.dataset.state))
const revealOnly = new URLSearchParams(location.search).get('demo') === 'reveal'
if (revealOnly) byId('play').querySelector('span').textContent = '播放出图过渡'
byId('play').addEventListener('click', revealOnly ? () => selectScene('success') : play)
action.addEventListener('click', () => {
  if (stage.dataset.state === 'developing') {
    interrupt()
    render('success')
    return
  }
  if (stage.dataset.state === 'error') {
    play()
    return
  }
  const reloading = stage.dataset.state === 'preview-error'
  interrupt()
  if (reloading) resultImage.src = resultImage.getAttribute('src')
  action.disabled = true
  action.textContent = reloading ? '正在加载…' : '正在查询…'
  byId('announcement').textContent = action.textContent
  timer = setTimeout(showPrint, 650)
})
byId('reduce').addEventListener('click', () => setReduced(!reduced))
systemMotion.addEventListener('change', event => setReduced(event.matches))
setInterval(() => {
  if (document.hidden || !['generating','submitting'].includes(stage.dataset.state)) return
  updateClock()
}, 500)
setReduced(reduced)
render('generating')

(() => {
  const byId = (id) => document.getElementById(id);
  const picker = byId('picker');
  const sheet = byId('sheet');
  const photo = byId('photo');
  const reference = byId('reference');
  const sample = byId('sample');
  const paint = sample.getContext('2d');
  const widthInput = byId('width');
  const heightInput = byId('height');
  const frames = [
    { ratio: '1:1', name: '方形', sizes: [['1K', 1024, 1024], ['2K', 2048, 2048]] },
    { ratio: '4:3', name: '横向画幅', sizes: [['2K', 2048, 1536]] },
    { ratio: '3:2', name: '横向画幅', sizes: [['2K', 1536, 1024]] },
    { ratio: '16:9', name: '横向宽屏', sizes: [['2K', 2048, 1152], ['4K', 3840, 2160]] },
    { ratio: '3:4', name: '竖向画幅', sizes: [['2K', 1536, 2048]] },
    { ratio: '2:3', name: '竖向画幅', sizes: [['2K', 1024, 1536]] },
    { ratio: '9:16', name: '竖向长幅', sizes: [['2K', 1152, 2048], ['4K', 2160, 3840]] },
    { ratio: 'custom', name: '自定义', sizes: [] },
  ];
  let committed = { ratio: '16:9', tier: '4K', width: 3840, height: 2160 };
  let draft = { ...committed };
  let paintedSize = '';

  // Keep the girl's face in portrait crops, and allow more room for the dog in landscapes.
  function cropAnchor(ratio) {
    const x = Math.min(.60, Math.max(.28, .14 + (ratio - 1) * 1.4));
    return { x, y: .13 };
  }

  function paintSample(width, height) {
    const size = width + 'x' + height;
    if (!reference.naturalWidth || size === paintedSize) return;
    const ratio = width / height;
    const anchor = cropAnchor(ratio);
    const sourceWidth = Math.min(reference.naturalWidth, reference.naturalHeight * ratio);
    const sourceHeight = sourceWidth / ratio;
    const left = (reference.naturalWidth - sourceWidth) * anchor.x;
    const top = (reference.naturalHeight - sourceHeight) * anchor.y;
    sample.width = width;
    sample.height = height;
    paint.imageSmoothingQuality = 'high';
    paint.drawImage(reference, left, top, sourceWidth, sourceHeight, 0, 0, width, height);
    paintedSize = size;
  }

  function reducedRatio(width, height) {
    let a = width;
    let b = height;
    while (b) [a, b] = [b, a % b];
    return (width / a) + ':' + (height / a);
  }

  function customError(width, height) {
    if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width <= 0 || height <= 0) return '请输入有效的宽度和高度。';
    if (Math.max(width, height) > 3840) return '每条边最多 3840 px。';
    if (width % 16 || height % 16) return '宽和高须为 16 px 的倍数。';
    if (Math.max(width, height) > 3 * Math.min(width, height)) return '长边最多为短边的 3 倍。';
    if (width * height < 655360 || width * height > 8294400) return '总像素须在 655,360 至 8,294,400 之间。';
    return '';
  }

  function fitPhoto() {
    const { width, height } = draft;
    if (!width || !height) return;
    const scale = Math.min(sheet.clientWidth / width, sheet.clientHeight / height);
    photo.style.width = (width * scale) + 'px';
    photo.style.height = (height * scale) + 'px';
  }

  function update() {
    const { width, height, ratio, tier } = draft;
    const custom = ratio === 'custom';
    const validDimensions = Number.isSafeInteger(width) && width > 0 && Number.isSafeInteger(height) && height > 0;
    const error = custom ? customError(width, height) : '';
    const actualRatio = validDimensions ? reducedRatio(width, height) : '—';
    const frame = frames.find((entry) => entry.ratio === actualRatio);
    const dimensions = validDimensions ? width + ' × ' + height + ' px' : '—';
    byId('size-heading').textContent = custom ? '自定义像素' : '输出分辨率';
    byId('sizes').hidden = custom;
    byId('custom-fields').hidden = !custom;
    byId('x-dim').textContent = width > 0 ? width + ' px' : '—';
    byId('y-dim').textContent = height > 0 ? height + ' px' : '—';
    byId('ratio-readout').textContent = actualRatio;
    byId('orientation').textContent = frame?.name ?? (validDimensions ? (width > height ? '横向画幅' : '竖向画幅') : '自定义画幅');
    byId('summary').textContent = dimensions;
    byId('error').textContent = error;
    byId('error').hidden = !error;
    byId('apply').disabled = !!error;
    byId('swap').disabled = !validDimensions;
    photo.style.visibility = validDimensions && !error ? '' : 'hidden';
    if (validDimensions && !error) paintSample(width, height);
    for (const input of [widthInput, heightInput]) input.setAttribute('aria-invalid', String(!!error));
    for (const button of byId('ratios').children) button.setAttribute('aria-pressed', String(button.dataset.ratio === ratio));
    for (const button of byId('sizes').children) button.setAttribute('aria-pressed', String(button.dataset.tier === tier));
    fitPhoto();
  }

  function loadFrame(frame) {
    const sizes = byId('sizes');
    sizes.replaceChildren();
    for (const [tier, width, height] of frame.sizes) {
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'size-tile';
      button.dataset.tier = tier;
      button.innerHTML = '<b>' + tier + '</b><small>' + width + ' × ' + height + '</small>';
      button.addEventListener('click', () => {
        draft = { ratio: frame.ratio, tier, width, height };
        update();
      });
      sizes.append(button);
    }
    widthInput.value = draft.width || '';
    heightInput.value = draft.height || '';
    update();
  }

  for (const frame of frames) {
    const button = document.createElement('button');
    const custom = frame.ratio === 'custom';
    const label = custom ? '自定义' : frame.ratio;
    button.className = 'ratio-tile';
    button.type = 'button';
    button.dataset.ratio = frame.ratio;
    button.setAttribute('aria-label', custom ? '自定义像素尺寸' : label + ' ' + frame.name);
    button.innerHTML = '<span class="icon-wrap" aria-hidden="true"><i class="shape"></i></span><b>' + label + '</b>';
    const icon = button.querySelector('i');
    const [w, h] = custom ? [1, 1] : frame.ratio.split(':').map(Number);
    icon.classList.toggle('custom-shape', custom);
    if (!custom) {
      const ratio = w / h;
      const anchor = cropAnchor(ratio);
      icon.style.backgroundImage = 'url("' + reference.getAttribute('src') + '")';
      icon.style.backgroundPosition = (anchor.x * 100) + '% ' + (anchor.y * 100) + '%';
      icon.style.aspectRatio = w + ' / ' + h;
      icon.style.setProperty('--thumb-ratio', ratio);
      icon.style.width = 'min(100%, ' + Math.min(60 * ratio, 78) + 'px)';
    }
    button.addEventListener('click', () => {
      if (frame.ratio === draft.ratio) return;
      if (custom) {
        draft = { ...draft, ratio: 'custom' };
      } else {
        const [tier, width, height] = frame.sizes.find(([tier]) => tier === draft.tier) ?? frame.sizes[0];
        draft = { ratio: frame.ratio, tier, width, height };
      }
      loadFrame(frame);
    });
    byId('ratios').append(button);
  }

  for (const input of [widthInput, heightInput]) {
    input.addEventListener('input', () => {
      draft.width = widthInput.valueAsNumber;
      draft.height = heightInput.valueAsNumber;
      update();
    });
  }
  byId('swap').addEventListener('click', () => {
    [draft.width, draft.height] = [draft.height, draft.width];
    widthInput.value = draft.width;
    heightInput.value = draft.height;
    update();
  });

  function show() {
    draft = { ...committed };
    picker.showModal();
    loadFrame(frames.find((frame) => frame.ratio === draft.ratio));
  }
  function showCommitted() {
    const { width, height, tier, ratio } = committed;
    const anchor = cropAnchor(width / height);
    reference.style.aspectRatio = width + ' / ' + height;
    reference.style.objectPosition = (anchor.x * 100) + '% ' + (anchor.y * 100) + '%';
    reference.style.width = 'min(100%, ' + (48 * width / height) + 'dvh)';
    byId('committed').textContent = reducedRatio(width, height) + ' · ' + (ratio === 'custom' ? '自定义' : tier) + ' · ' + width + ' × ' + height;
  }
  byId('trigger').addEventListener('click', show);
  for (const id of ['cancel', 'close']) byId(id).addEventListener('click', () => picker.close());
  byId('apply').addEventListener('click', () => {
    committed = { ...draft };
    showCommitted();
    picker.close();
  });
  picker.addEventListener('close', () => byId('trigger').focus({ preventScroll: true }));
  picker.addEventListener('click', (event) => {
    if (event.target !== picker) return;
    const rect = picker.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) picker.close();
  });
  new ResizeObserver(fitPhoto).observe(sheet);
  reference.addEventListener('load', update);
  showCommitted();
  show();
})();

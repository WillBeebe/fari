// Memoria · The sleeping lake. All observations in this illustration are local.
(() => {
  'use strict';

  const host = document.querySelector('[data-cid-mount="memoria"]');
  const stage = host.querySelector('[data-cid-stage]');
  const art = stage.querySelector('svg');
  const controls = host.querySelector('[data-cid-controls]');
  const toggle = controls.querySelector('.cid-btn-strong');
  const reply = host.querySelector('[data-cid-reply]');
  const theme = document.querySelector('[data-eco-theme-toggle]');

  // Extend the study’s central 800 × 480 view sideways, never stretching the moon.
  const noise = n => {
    const value = Math.sin(n * 73.21 + 3.8) * 41731;
    return value - Math.floor(value);
  };
  function add(group, shape, attrs) {
    const node = document.createElementNS(art.namespaceURI, shape);
    for (const [name, value] of Object.entries(attrs)) {
      node.setAttribute(name, value.toFixed(2));
    }
    group.append(node);
  }

  // Without scripting the five simpler shorelines and the moon remain visible.
  art.querySelectorAll('.ridges path').forEach((ridge, j) => {
    let outline = 'M-1200 293';
    for (let i = -177; i <= 295; i++) {
      const x = i * 6.8;
      const rise = Math.min(Math.abs(x - 400) / 6, 115);
      const y = 213 + j * 16 + Math.sin(x / 80 + j) * 18 + Math.sin(x / 29 + j) * 5
        + Math.sin(x / 12) * 2 - rise + noise(i + j) * 4;
      outline += `L${x.toFixed(1)} ${y.toFixed(1)}`;
    }
    ridge.setAttribute('d', outline + 'V293Z');
  });
  const stars = art.querySelector('.stars');
  const water = art.querySelector('.water');
  for (let j = 0; j < 384; j++) {
    add(stars, 'circle', {
      cx: noise(j) * 3200 - 1200, cy: noise(j + 63) * 216,
      r: .6 + noise(j + 18), opacity: .2 + noise(j + 70) * .7
    });
    const x = noise(j + 2) * 3200 - 1200;
    const y = 292 + noise(j) * 183;
    add(water, 'line', { x1: x, x2: x + noise(j + 42) * 86, y1: y, y2: y, opacity: noise(j + 82) * .4 });
  }
  const reflection = art.querySelector('.reflection');
  reflection.replaceChildren();
  for (let j = 0; j < 43; j++) {
    const y = 295 + j * 4.4;
    const x = 402 + Math.sin(j * 2.1) * 14;
    const length = 55 * (.23 + noise(j) * .85);
    add(reflection, 'line', { x1: x - length, x2: x + length, y1: y, y2: y, opacity: .9 - j * .018 });
  }
  const wake = art.querySelector('.wake');
  for (let j = 0; j < 7; j++) {
    add(wake, 'ellipse', { cx: 400, cy: 340, rx: 45 + j * 40, ry: 8 + j * 7, opacity: 1 - j * .09 });
  }

  let heldBy = null;
  const quiet = reply.textContent;
  function setAwake(awake) {
    host.dataset.awake = String(awake);
    toggle.textContent = awake ? 'Let it sleep' : 'Wake the water';
    reply.textContent = awake ? 'A familiar slowdown. You may want to take a look.' : quiet;
    host.dispatchEvent(new CustomEvent('catena:identity-state', {
      bubbles: true, detail: { slug: 'memoria', state: Number(awake), reply: reply.textContent }
    }));
  }
  function release() {
    if (heldBy === null) return;
    heldBy = null;
    setAwake(false);
  }
  stage.addEventListener('pointerdown', event => {
    if (event.button !== 0 || heldBy !== null) return;
    if (event.isTrusted) stage.setPointerCapture(event.pointerId);
    heldBy = event.pointerId;
    setAwake(true);
  });
  for (const name of ['pointerup', 'pointercancel', 'lostpointercapture']) {
    stage.addEventListener(name, event => {
      if (heldBy === event.pointerId) release();
    });
  }
  stage.addEventListener('keydown', event => {
    if (event.key !== ' ' && event.key !== 'Enter') return;
    event.preventDefault();
    if (heldBy !== null || event.repeat) return;
    heldBy = event.key;
    setAwake(true);
  });
  stage.addEventListener('keyup', event => {
    if (heldBy === event.key) release();
  });
  stage.addEventListener('blur', release);
  window.addEventListener('blur', release);

  // Single activation is an alternative to timing a hold or keeping a key down.
  const switchState = () => setAwake(host.dataset.awake !== 'true');
  stage.addEventListener('click', event => {
    if (event.detail === 0 && heldBy === null) switchState();
  });
  toggle.addEventListener('click', switchState);
  controls.querySelector('[data-cid-reset]').addEventListener('click', () => setAwake(false));
  stage.disabled = false;
  controls.hidden = false;
  host.dataset.cidMounted = 'true';
  setAwake(false);

  // Memoria ships without the main site’s shell script. Start at night by design.
  theme.hidden = false;
  theme.addEventListener('click', () => {
    const light = theme.getAttribute('aria-pressed') !== 'true';
    theme.setAttribute('aria-pressed', String(light));
    theme.textContent = light ? 'Dark mode' : 'Light mode';
    document.documentElement.dataset.theme = light ? 'light' : 'dark';
    document.body.dataset.worldMode = light ? 'alt' : 'native';
    document.querySelector('meta[name="theme-color"]').content = light ? '#eef5f1' : '#071423';
  });
})();

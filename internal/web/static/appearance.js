// appearance.js - the Appearance button and its panel: light / dark / system and the colour palette. Both are personal
// and saved in this browser, so the panel is on the sign-in page too and needs no role.

import { h, uid } from './ui.js';
import { icon } from './icons.js';
import {
  MODES, PALETTES, currentMode, currentPalette, setMode, setPalette, paintSwatch, onThemeChange,
} from './theme.js';

function modeOption(name, m) {
  const input = h('input', {
    type: 'radio', name, value: m.id, checked: m.id === currentMode(), 'data-test': 'theme-option', onchange: () => setMode(m.id),
  });
  return h('label', { class: 'seg-option' }, input, h('span', { class: 'seg-face' }, icon(m.icon), m.label));
}

function paletteOption(name, p) {
  const input = h('input', {
    type: 'radio', name, value: p.id, checked: p.id === currentPalette(), 'data-test': 'palette-option', onchange: () => setPalette(p.id),
  });
  return h('label', { class: 'swatch-option' }, input, h('span', { class: 'swatch-face' },
    h('span', { class: 'swatch', 'aria-hidden': 'true' }),
    h('span', { class: 'swatch-name' }, p.label)));
}

function buildPanel() {
  const modeName = uid('theme');
  const paletteName = uid('palette');
  return h('div', { class: 'appearance-panel', role: 'dialog', 'aria-label': 'Appearance', 'data-test': 'appearance-panel' },
    h('fieldset', { class: 'plain' },
      h('legend', { class: 'appearance-title' }, 'Mode'),
      h('div', { class: 'seg' }, MODES.map((m) => modeOption(modeName, m)))),
    h('fieldset', { class: 'plain' },
      h('legend', { class: 'appearance-title' }, 'Colour palette'),
      h('div', { class: 'swatches' }, PALETTES.map((p) => paletteOption(paletteName, p)))),
    h('p', { class: 'help' }, 'Saved in this browser. Status colours, such as DRY RUN and warnings, stay the same in every palette.'));
}

/** The button with its panel. */
export function appearanceControl() {
  let panel = null;
  let stopWatching = null;

  const button = h('button', {
    type: 'button',
    class: 'icon-btn',
    'aria-label': 'Appearance',
    'aria-expanded': 'false',
    title: 'Appearance',
    'data-test': 'appearance-toggle',
    onclick: () => (panel ? close() : open()),
  }, icon('palette'));
  const wrap = h('div', { class: 'appearance' }, button);

  function onDocClick(ev) {
    if (!wrap.contains(ev.target)) {
      close();
    }
  }

  function onKey(ev) {
    if (ev.key === 'Escape') {
      close();
      button.focus();
    }
  }

  function repaint() {
    for (const opt of panel.querySelectorAll('[data-test="palette-option"]')) {
      paintSwatch(opt.parentElement.querySelector('.swatch'), opt.value);
      opt.checked = opt.value === currentPalette(); // another tab may have changed it
    }
    for (const opt of panel.querySelectorAll('[data-test="theme-option"]')) {
      opt.checked = opt.value === currentMode();
    }
  }

  function open() {
    panel = buildPanel();
    wrap.appendChild(panel);
    repaint(); // the tiles read their surface colour, so they must be in the page first
    button.setAttribute('aria-expanded', 'true');
    document.addEventListener('click', onDocClick, true);
    panel.addEventListener('keydown', onKey);
    stopWatching = onThemeChange(repaint);
    panel.querySelector('input:checked').focus();
  }

  function close() {
    if (!panel) {
      return;
    }
    panel.remove();
    panel = null;
    stopWatching();
    button.setAttribute('aria-expanded', 'false');
    document.removeEventListener('click', onDocClick, true);
  }

  return wrap;
}

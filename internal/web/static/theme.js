// theme.js - light / dark / system mode and colour palettes, remembered per browser. The colours themselves are CSS
// tokens in app.css: <html data-theme data-palette> selects them. The status colours (danger, DRY RUN, LIVE) belong to
// no palette, so they mean the same thing everywhere; for that reason no palette has a red or amber accent.

const MODE_KEY = 'idl.theme';
const PALETTE_KEY = 'idl.palette';

export const MODES = [
  { id: 'light', label: 'Light', icon: 'sun' },
  { id: 'dark', label: 'Dark', icon: 'moon' },
  { id: 'system', label: 'System', icon: 'system' },
];

// The ids match the [data-palette] blocks in app.css (TestThemeTokens checks both ways).
export const PALETTES = [
  { id: 'default', label: 'Default' },
  { id: 'indigo', label: 'Indigo' },
  { id: 'teal', label: 'Teal' },
  { id: 'forest', label: 'Forest' },
  { id: 'plum', label: 'Plum' },
  { id: 'graphite', label: 'Graphite' },
];

const ACCENT_VARS = ['--accent', '--accent-text', '--accent-soft', '--focus'];
const DARK_ON_ACCENT = '#0b1220';
const MIN_CONTRAST = 4.5;

const media = window.matchMedia('(prefers-color-scheme: dark)');
const listeners = new Set();
let brandAccent = '';

function stored(key, allowed, fallback) {
  try {
    const v = localStorage.getItem(key);
    return allowed.some((o) => o.id === v) ? v : fallback;
  }
  catch (e) {
    return fallback;
  }
}

function store(key, value) {
  try {
    localStorage.setItem(key, value);
  }
  catch (e) {
    // private window or blocked storage: the choice lasts until the page is reloaded
  }
}

let mode = stored(MODE_KEY, MODES, 'system');
let palette = stored(PALETTE_KEY, PALETTES, 'default');

export function currentMode() {
  return mode;
}

export function currentPalette() {
  return palette;
}

/** The theme in effect: 'light' or 'dark'. */
export function resolvedTheme() {
  if (mode === 'system') {
    return media.matches ? 'dark' : 'light';
  }
  return mode;
}

// ---------------------------------------------------------------- brand accent

function rgb(hex) {
  const n = parseInt(hex.slice(1), 16);
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
}

function toHex(c) {
  return `#${c.map((v) => Math.round(v).toString(16).padStart(2, '0')).join('')}`;
}

function mix(a, b, share) {
  return a.map((v, i) => v + (b[i] - v) * share);
}

function luminance(c) {
  const [r, g, b] = c.map((v) => {
    const s = v / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(a, b) {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}

/** The accent tokens for a brand colour on this surface: it stays as given when it is readable on its soft tint. */
function brandTokens(hex, surfaceHex, theme) {
  const surface = rgb(surfaceHex);
  const base = rgb(hex);
  const soft = mix(surface, base, theme === 'dark' ? 0.18 : 0.08);
  const toward = theme === 'dark' ? [255, 255, 255] : [0, 0, 0];
  let accent = base;
  for (let share = 0.05; contrast(accent, soft) < MIN_CONTRAST && share <= 1; share += 0.05) {
    accent = mix(base, toward, share);
  }
  const white = [255, 255, 255];
  const dark = rgb(DARK_ON_ACCENT);
  return {
    '--accent': toHex(accent),
    '--accent-text': toHex(contrast(accent, white) >= contrast(accent, dark) ? white : dark),
    '--accent-soft': toHex(soft),
    '--focus': toHex(accent),
  };
}

/** Puts the brand colour on el when it shows the Default palette; anything else clears it. */
function paintBrand(el, theme, usesBrand) {
  for (const name of ACCENT_VARS) {
    el.style.removeProperty(name);
  }
  if (!brandAccent || !usesBrand) {
    return;
  }
  const surface = getComputedStyle(el).getPropertyValue('--surface').trim();
  for (const [name, value] of Object.entries(brandTokens(brandAccent, surface, theme))) {
    el.style.setProperty(name, value);
  }
}

/** Sets the colours of a palette preview tile: it follows the page's theme and shows the brand as Default does. */
export function paintSwatch(el, paletteId) {
  const theme = resolvedTheme();
  el.dataset.theme = theme;
  el.dataset.palette = paletteId;
  paintBrand(el, theme, paletteId === 'default');
}

// ---------------------------------------------------------------- apply

function apply() {
  const root = document.documentElement;
  const theme = resolvedTheme();
  root.dataset.theme = theme;
  root.dataset.palette = palette;
  paintBrand(root, theme, palette === 'default');
  for (const fn of listeners) {
    fn();
  }
}

/** The accent from the branding folder (#rrggbb, or '' for none). It colours the Default palette. */
export function setBrandAccent(hex) {
  brandAccent = hex || '';
  apply();
}

export function setMode(next) {
  mode = next;
  store(MODE_KEY, next);
  apply();
}

export function setPalette(next) {
  palette = next;
  store(PALETTE_KEY, next);
  apply();
}

/** Calls fn whenever the look changes; returns the function that stops it. */
export function onThemeChange(fn) {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

media.addEventListener('change', () => {
  if (mode === 'system') {
    apply();
  }
});

// Another tab changed the setting.
window.addEventListener('storage', (ev) => {
  if (ev.key === MODE_KEY || ev.key === PALETTE_KEY) {
    mode = stored(MODE_KEY, MODES, 'system');
    palette = stored(PALETTE_KEY, PALETTES, 'default');
    apply();
  }
});

apply();

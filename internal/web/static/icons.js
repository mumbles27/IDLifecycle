// icons.js - the line icons of the shell, drawn on a 24x24 grid. Inline SVG built with the DOM, so no asset requests
// and nothing for the CSP to object to. They inherit the text colour.

const SVG_NS = 'http://www.w3.org/2000/svg';

const PATHS = {
  dashboard: 'M4 4h7v7H4z M13 4h7v4h-7z M13 10h7v10h-7z M4 13h7v7H4z',
  approvals: 'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0z M8.5 12.5l2.5 2.5 4.5-5',
  runs: 'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0z M10 8.5l5.5 3.5-5.5 3.5z',
  preview: 'M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z M15 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0z',
  identities: 'M16 20v-1.5a3.5 3.5 0 0 0-3.5-3.5h-6A3.5 3.5 0 0 0 3 18.5V20 M13 7.5a3.5 3.5 0 1 1-7 0 3.5 3.5 0 0 1 7 0z M21 20v-1.5a3.5 3.5 0 0 0-2.5-3.35 M15.5 4.2a3.5 3.5 0 0 1 0 6.6',
  manual: 'M14 20v-1.5a3.5 3.5 0 0 0-3.5-3.5h-5A3.5 3.5 0 0 0 2 18.5V20 M11.5 7.5a3.5 3.5 0 1 1-7 0 3.5 3.5 0 0 1 7 0z M18 8v6 M15 11h6',
  leavers: 'M9 20H5.5A1.5 1.5 0 0 1 4 18.5v-13A1.5 1.5 0 0 1 5.5 4H9 M15.5 16.5L20 12l-4.5-4.5 M20 12H9',
  audit: 'M3.5 12a8.5 8.5 0 1 0 2.6-6.1L3.5 8.5 M3.5 4v4.5H8 M12 7.5V12l3 2',
  mappings: 'M4 8h13 M13.5 4.5L17 8l-3.5 3.5 M20 16H7 M10.5 12.5L7 16l3.5 3.5',
  roles: 'M12 3l7.5 3v5.5c0 4.5-3.2 8-7.5 9.5-4.3-1.5-7.5-5-7.5-9.5V6z M9 12l2 2 4-4.5',
  lifecycle: 'M20 11a8 8 0 0 0-14.5-3.5L3.5 10 M3.5 5v5h5 M4 13a8 8 0 0 0 14.5 3.5l2-2.5 M20.5 19v-5h-5',
  retention: 'M4 5h16v4H4z M5.5 9v10h13V9 M10 13h4',
  placement: 'M3.5 6.5A1.5 1.5 0 0 1 5 5h4l2 2.5h8A1.5 1.5 0 0 1 20.5 9v9a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 18z',
  matching: 'M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1 M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1',
  sources: 'M20 6c0 1.66-3.6 3-8 3S4 7.66 4 6s3.6-3 8-3 8 1.34 8 3z M4 6v12c0 1.66 3.6 3 8 3s8-1.34 8-3V6 M4 12c0 1.66 3.6 3 8 3s8-1.34 8-3',
  settings: 'M4 7h9 M17 7h3 M4 17h3 M11 17h9 M15 5v4 M9 15v4',
  tables: 'M4 5h16v14H4z M4 10h16 M4 15h16 M10 5v14',
  users: 'M16 8a4 4 0 1 1-8 0 4 4 0 0 1 8 0z M4.5 20.5a7.5 7.5 0 0 1 15 0',
  sun: 'M16 12a4 4 0 1 1-8 0 4 4 0 0 1 8 0z M12 2.5v2 M12 19.5v2 M2.5 12h2 M19.5 12h2 M5.3 5.3l1.4 1.4 M17.3 17.3l1.4 1.4 M5.3 18.7l1.4-1.4 M17.3 6.7l1.4-1.4',
  moon: 'M20 14.5A8 8 0 1 1 9.5 4a6.5 6.5 0 0 0 10.5 10.5z',
  system: 'M3.5 5h17v11h-17z M9 20h6 M12 16v4',
  palette: 'M12 3a9 9 0 1 0 0 18c1.4 0 2-1 2-2 0-1.4-1-1.6-1-3 0-1 .8-2 2-2h2.5c2 0 3.5-1.5 3.5-3.5C21 6.3 17 3 12 3z M7.5 11.5h.01 M10.5 7.5h.01 M15 7.5h.01',
  menu: 'M4 7h16 M4 12h16 M4 17h16',
};

/** A decorative icon by name; a label belongs on whatever contains it. */
export function icon(name, cls = '') {
  const svg = document.createElementNS(SVG_NS, 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('class', `icon ${cls}`.trim());
  svg.setAttribute('aria-hidden', 'true');
  const path = document.createElementNS(SVG_NS, 'path');
  path.setAttribute('d', PATHS[name] || '');
  svg.appendChild(path);
  return svg;
}

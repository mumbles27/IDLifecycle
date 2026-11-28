// theme-boot.js - classic script in <head>: sets the theme before the first paint so a dark page never flashes
// white. theme.js owns everything else (it runs later, as a module). Keep the storage keys in step with it.
(function () {
  var mode = 'system';
  var palette = 'default';
  try {
    mode = localStorage.getItem('idl.theme') || mode;
    palette = localStorage.getItem('idl.palette') || palette;
  }
  catch (e) {
    // storage blocked: the defaults apply
  }
  var dark = mode === 'dark' || (mode !== 'light' && window.matchMedia('(prefers-color-scheme: dark)').matches);
  document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light');
  document.documentElement.setAttribute('data-palette', palette);
}());

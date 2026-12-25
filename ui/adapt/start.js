/* Replaces upstream start.js: everything is loaded, wire the pages up.
 * Runs after uiState hydration, DOM relocation and the upstream scripts.
 * The window opens on ?view=, else the kept magpie.lastView, else Providers.
 */
function __kgStart() {
  magpie.start()
  navHides()
  var OPEN_VIEWS = ['providers', 'plugins', ...magpie.pages()]
  var asked = params.get('view') || ''
  var kept = ''
  try {
    kept = localStorage.getItem('magpie.lastView') || ''
  } catch (e) {
    /* none kept */
  }
  var first = OPEN_VIEWS.indexOf(asked) >= 0 ? asked : OPEN_VIEWS.indexOf(kept) >= 0 ? kept : 'providers'
  // settings no longer has a page of its own; the embedded blocks live on
  // Gateway and Masking.
  if (first === 'settings') first = 'gateway'
  if (first === 'agents') first = 'providers'
  if (mode === 'window' && !sideNav()) slide($('#nav'), 'nav')
  show(first)
  load()
  // Settings feed the embedded blocks (port, LAN, CORS, allow list, masking),
  // so read them once in the background even before a page asks for them.
  if (typeof loadSettings === 'function') {
    loadSettings().catch(function () {})
  }
}

__kgStart()

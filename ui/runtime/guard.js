/* Kettu navigation guard for the single-file Magpie port.
 *
 * Kettu stops a plugin page that navigates or reloads itself (the host sees
 * the URL change and terminates the page; no error is thrown). This runs
 * first in the inline script, before the bridge and every upstream core
 * script:
 *
 *   - history.replaceState / pushState are pure no-ops (bridge.js installs
 *     the same no-ops; the page URL never changes);
 *   - location.reload() / replace() / assign() are neutralised at runtime
 *     where the engine allows overriding them. Engines mark them
 *     [LegacyUnforgeable], so scripts/ui-port.mjs also rewrites every call
 *     to window.__kgNoop at build time;
 *   - capture-phase clicks on a[href] never navigate: same-page # anchors
 *     only get preventDefault(), http(s) links open through the bridge's
 *     openExternal (unless the link carries its own onclick handler, which
 *     already opens it), everything else is only prevented. Buttons,
 *     summaries, labels and form controls are never intercepted.
 */
(function () {
  'use strict'
  var W = typeof window !== 'undefined' ? window : globalThis
  var D = W.document

  function noop() {
    return undefined
  }
  W.__kgNoop = noop
  W.__kgNavGuard = true

  // Browsers make location.reload/replace/assign unforgeable, so overriding
  // them may throw or be ignored; the build-time rewrite is the guarantee.
  try {
    var loc = W.location
    var proto = loc && Object.getPrototypeOf ? Object.getPrototypeOf(loc) : null
    var names = ['reload', 'replace', 'assign']
    for (var i = 0; i < names.length; i++) {
      try {
        if (proto) Object.defineProperty(proto, names[i], { value: noop, writable: true, configurable: true })
      } catch (e) {
        /* not overridable on the prototype */
      }
      try {
        if (loc) Object.defineProperty(loc, names[i], { value: noop, writable: true, configurable: true })
      } catch (e) {
        /* not overridable on the instance */
      }
    }
  } catch (e) {
    /* engine keeps the native methods; build-time rewrite covers calls */
  }

  function openExternal(url) {
    try {
      var B = W.__kgBridge
      if (!B || typeof B.openExternal !== 'function') return
      var p = B.openExternal(url, 'open')
      if (p && typeof p.catch === 'function') p.catch(function () {})
    } catch (e) {
      /* bridge unavailable */
    }
  }

  function onClick(ev) {
    if (!ev) return
    var t = ev.target
    if (t && t.nodeType !== 1) t = t.parentElement
    if (!t || typeof t.closest !== 'function') return
    // Never intercept buttons, summaries, labels or form controls.
    if (t.closest('button, summary, label, input, select, textarea, option, [contenteditable="true"]')) return
    var a = t.closest('a[href]')
    if (!a) return
    ev.preventDefault()
    // A link with its own click handler (markdown, release notes, routing
    // info) prevents default and opens externally itself: don't open twice.
    if (a.onclick) return
    var href = a.getAttribute('href') || ''
    if (/^https?:\/\//i.test(href)) openExternal(href)
  }

  if (D && typeof D.addEventListener === 'function') {
    D.addEventListener('click', onClick, true)
  }
})()

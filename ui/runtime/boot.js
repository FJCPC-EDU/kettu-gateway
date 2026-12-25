/* Boot tail: hydration -> DOM relocation -> upstream app -> start.
 * Injected after the app factory definition. The app factory returns
 * { exports, afterBoot }; exports expose upstream top-level functions the
 * rest of the code reaches through `window.<name>` (classic-script semantics).
 */
(function () {
  'use strict'
  var started = false
  window.__kgBoot = function () {
    if (started) return
    started = true
    var B = window.__kgBridge
    function fail(e) {
      if (window.console && window.console.error) window.console.error('[kettu-gateway] boot failed', e)
      window.__kgBootError && window.__kgBootError(e)
    }
    try {
      B.ready()
        .then(function () {
          var app
          try {
            app = window.__kgApp()
          } catch (e) {
            fail(e)
            return
          }
          // Relocate after the app factory ran: the upstream plugin kernel
          // creates #view-gateway and #view-masking while the core scripts
          // register their pages, so those hosts exist only now.
          try {
            window.__kgRelocate()
          } catch (e) {
            if (window.console && window.console.error) window.console.error('[kettu-gateway] relocate', e)
          }
          var ex = (app && app.exports) || {}
          Object.keys(ex).forEach(function (k) {
            try {
              window[k] = ex[k]
            } catch (e) {
              /* non-writable globals are skipped */
            }
          })
          try {
            app.afterBoot()
          } catch (e) {
            fail(e)
          }
        })
        .catch(fail)
    } catch (e) {
      fail(e)
    }
  }
})()

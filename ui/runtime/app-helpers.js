/* Inserted at the top of the Magpie app scope (inside __kgApp). */
function __kgSetIcon(img, file) {
  var B = window.__kgBridge
  var key = String(file || '')
  if (!img) return
  try {
    img.src = B.iconUrlSync(key)
  } catch (e) {
    /* ignore */
  }
  B.iconUrl(key).then(
    function (url) {
      if (url && img.src !== url) img.src = url
    },
    function () {
      /* the monogram placeholder stays */
    },
  )
}

function __kgMaskSpan(file, failed) {
  var B = window.__kgBridge
  var key = String(file || '')
  var span = document.createElement('span')
  span.className = 'mask'
  function paint(url) {
    try {
      span.style.setProperty('--i', 'url("' + url + '")')
    } catch (e) {
      /* ignore */
    }
  }
  paint(B.iconMaskSync ? B.iconMaskSync(key) : B.iconUrlSync(key))
  B.iconUrl(key, true).then(
    function (url) {
      if (!url) {
        if (failed) {
          try { failed() } catch (e) {}
        }
        return
      }
      if (typeof Image === 'function') {
        try {
          var probe = new Image()
          probe.onload = function () { paint(url) }
          probe.onerror = function () {
            if (failed) {
              try { failed() } catch (e) {}
            }
          }
          probe.src = url
          return
        } catch (e) {
          /* fall through to paint */
        }
      }
      paint(url)
    },
    function () {
      if (failed) {
        try { failed() } catch (e) {}
      }
    },
  )
  return span
}

/* View routing for the seven Kettu pages: removed pages never become visible. */
function __kgRedirectView(v) {
  if (v === 'settings') return 'gateway'
  if (v === 'agents' || v === 'sessions' || v === 'library' || v === 'artifacts') return 'providers'
  return v
}

/* Kettu page runtime for the Magpie 1:1 frontend port.
 *
 * Runs inside the single inline <script> of plugin/sh.kettu/ui/index.html,
 * before the upstream Magpie application code. It is the only part of the
 * page that talks to Tier 2 (`window.kettu`):
 *
 *   - transport:  postMessage <= 50 messages/s (sliding window), RPC envelopes
 *   - HTTP:       window.fetch('api/...') -> rpc http.request (+ http.chunk)
 *   - state:      localStorage shim persisted through bridge uiState.*
 *   - icons:      bridge.icon(name) -> data:/blob: URL (lazy, cached)
 *   - links:      window.open / api/open -> openExternal (no page navigation)
 *   - events:     state / usage / plugin.install, <= 10/s, deferred while hidden
 *   - theme:      Kettu tokens/theme mode mapped onto Magpie's CSS variables
 *
 * In a plain browser (or the fake DOM tests) there is no `window.kettu`:
 * a mock host answers every request from the recorded golden fixtures
 * (`window.__KG_GOLDEN`) so the seven pages can be developed and tested
 * without the Go gateway.
 */
(function () {
  'use strict'

  var W = typeof window !== 'undefined' ? window : globalThis
  var D = W.document
  var host = W.kettu && typeof W.kettu.postMessage === 'function' ? W.kettu : null
  var isMock = !host
  var GOLDEN = W.__KG_GOLDEN || {}

  // Trusted Types: a Kettu page may enforce require-trusted-types-for
  // 'script'. The upstream Magpie code assigns innerHTML strings in several
  // places (static templates only), so install the same permissive default
  // policy the previous console shipped. A host that already owns one wins.
  try {
    if (W.trustedTypes && typeof W.trustedTypes.createPolicy === 'function') {
      try {
        W.trustedTypes.createPolicy('default', {
          createHTML: function (s) {
            return String(s)
          },
          createScript: function (s) {
            return String(s)
          },
          createScriptURL: function (s) {
            return String(s)
          },
        })
      } catch (e) {
        /* host already installed a default policy */
      }
    }
  } catch (e) {
    /* ignore */
  }

  var RATE_WINDOW_MS = 1000
  var RATE_MAX_PER_WINDOW = 48 // Kettu hard limit is 50/s; keep a margin
  var DEFAULT_RPC_TIMEOUT = 30000
  var HTTP_TIMEOUT = 60000
  var CHUNK_LIMIT = 700 * 1024

  // ------------------------------------------------------------------ utils
  function clone(v) {
    if (v === undefined) return undefined
    try {
      return JSON.parse(JSON.stringify(v))
    } catch (e) {
      return v
    }
  }
  function delay(ms) {
    return new Promise(function (resolve) {
      setTimeout(resolve, ms)
    })
  }
  function errFrom(obj, fallback) {
    var e = new Error((obj && typeof obj.message === 'string' && obj.message) || fallback || 'Request failed')
    if (obj && typeof obj.code === 'number') e.code = obj.code
    if (obj && obj.data !== undefined) e.data = obj.data
    if (obj && typeof obj.status === 'number') e.status = obj.status
    return e
  }
  function abortError() {
    var e = new Error('The operation was aborted')
    e.name = 'AbortError'
    e.code = 20
    return e
  }

  // --------------------------------------------------------- rate-limited send
  var sentTimes = []
  var sendQueue = []
  var flushing = false
  var sentTotal = 0
  var droppedTotal = 0

  function flushQueue() {
    if (flushing) return
    flushing = true
    function step() {
      if (!sendQueue.length) {
        flushing = false
        return
      }
      var now = Date.now()
      while (sentTimes.length && now - sentTimes[0] >= RATE_WINDOW_MS) sentTimes.shift()
      if (sentTimes.length >= RATE_MAX_PER_WINDOW) {
        var wait = RATE_WINDOW_MS - (now - sentTimes[0]) + 4
        setTimeout(step, wait > 0 ? wait : 4)
        return
      }
      sentTimes.push(now)
      sentTotal++
      var item = sendQueue.shift()
      try {
        item.go()
        item.resolve()
      } catch (e) {
        item.reject(e)
      }
      // send the next one in a new task so bursts never starve the event loop
      setTimeout(step, 0)
    }
    step()
  }
  function acquireSlot(go) {
    return new Promise(function (resolve, reject) {
      sendQueue.push({ go: go, resolve: resolve, reject: reject })
      flushQueue()
    })
  }

  // ---------------------------------------------------------------- envelopes
  var seq = 0
  var pending = {}
  var listeners = []

  function hostPost(msg) {
    host.postMessage(msg)
  }

  function publish(msg) {
    if (isMock) {
      // the mock host answers asynchronously, like a real Tier 2 round trip
      setTimeout(function () {
        mockReceive(msg)
      }, 0)
      return Promise.resolve()
    }
    return acquireSlot(function () {
      hostPost(msg)
    })
  }

  function rpc(method, params, opts) {
    opts = opts || {}
    var id = 'kg-' + ++seq
    var timeoutMs = typeof opts.timeout === 'number' ? opts.timeout : DEFAULT_RPC_TIMEOUT
    return new Promise(function (resolve, reject) {
      var timer = setTimeout(function () {
        if (pending[id]) {
          delete pending[id]
          reject(errFrom({ code: -32000, message: 'RPC timeout: ' + method }, 'RPC timeout: ' + method))
        }
      }, timeoutMs)
      if (timer && timer.unref) timer.unref()
      pending[id] = {
        resolve: resolve,
        reject: reject,
        timer: timer,
        envelope: { type: 'rpc', reqId: id, method: method, params: params !== undefined ? params : {} },
      }
      acquireSlot(function () {
        if (isMock) {
          setTimeout(function () {
            mockReceive(pending[id] && pending[id].envelope)
          }, 0)
        } else {
          hostPost(pending[id].envelope)
        }
      }).catch(function (e) {
        if (pending[id]) {
          delete pending[id]
          clearTimeout(timer)
          reject(e)
        }
      })
    })
  }

  function bridgeSend(method, params, timeoutMs) {
    var id = 'kgb-' + ++seq
    var ms = typeof timeoutMs === 'number' ? timeoutMs : 8000
    return new Promise(function (resolve, reject) {
      var timer = setTimeout(function () {
        if (pending[id]) {
          delete pending[id]
          reject(errFrom({ code: -32000, message: 'bridge timeout: ' + method }))
        }
      }, ms)
      if (timer && timer.unref) timer.unref()
      var env = { type: 'bridge', reqId: id, method: method, params: params !== undefined ? params : {} }
      pending[id] = { resolve: resolve, reject: reject, timer: timer, envelope: env }
      acquireSlot(function () {
        if (isMock) {
          setTimeout(function () {
            mockReceive(env)
          }, 0)
        } else {
          hostPost(env)
        }
      }).catch(function (e) {
        if (pending[id]) {
          delete pending[id]
          clearTimeout(timer)
          reject(e)
        }
      })
    })
  }

  function settle(id, ok, payload, error) {
    var entry = pending[id]
    if (!entry) return
    delete pending[id]
    clearTimeout(entry.timer)
    if (ok) entry.resolve(payload)
    else entry.reject(errFrom(error || payload, 'Request failed'))
  }

  // ----------------------------------------------------- host message intake
  function onHostMessage(raw) {
    if (!raw) return
    var msg = raw
    // The host wraps nothing for ui.postMessage, but accept {message} too.
    if (msg && typeof msg === 'object' && msg.message && typeof msg.message === 'object' && !msg.type) msg = msg.message
    if (typeof msg !== 'object') return
    if (msg.type === 'rpc.result' || msg.type === 'bridge.result') {
      if (msg.ok) settle(String(msg.reqId), true, msg.result)
      else settle(String(msg.reqId), false, null, msg.error)
      return
    }
    if (msg.type === 'event' || msg.type === 'bridge.event' || (msg.event && msg.type !== 'rpc.result')) {
      handleHostEvent(msg.event, msg.data !== undefined ? msg.data : msg.payload)
    }
  }

  if (host && typeof host.onMessage === 'function') {
    try {
      host.onMessage(onHostMessage)
    } catch (e) {
      /* ignore */
    }
  }
  if (host && typeof host.onLocale === 'function') {
    try {
      host.onLocale(function (locale) {
        applyLocale(locale)
      })
    } catch (e) {
      /* ignore */
    }
  }

  // -------------------------------------------------------- host event rate
  var HOST_EVENT_GAP_MS = 100 // <= 10 events/s per event type
  var eventLast = {}
  var eventPending = {}
  var eventTimers = {}

  function normalizeEvent(name) {
    if (name === 'state' || name === 'gateway.state' || name === 'event.gateway.state') return 'state'
    if (name === 'usage') return 'usage'
    if (name === 'plugin.install' || name === 'plugins.install') return 'plugin.install'
    return ''
  }
  function dispatchHostEvent(name) {
    var data = eventPending[name]
    delete eventPending[name]
    eventLast[name] = Date.now()
    var handlers = W.__kgAppEvents
    try {
      if (handlers && typeof handlers[name] === 'function') handlers[name](data)
      else if (name === 'state' && typeof W.load === 'function') W.load(true)
    } catch (e) {
      if (W.console && W.console.error) W.console.error('[kettu-bridge] event ' + name, e)
    }
  }
  function handleHostEvent(rawName, data) {
    var name = normalizeEvent(rawName)
    if (!name) return
    eventPending[name] = data
    if (D && D.hidden) return // zero DOM work while the page is hidden
    var now = Date.now()
    var wait = HOST_EVENT_GAP_MS - (now - (eventLast[name] || 0))
    if (wait <= 0) {
      clearTimeout(eventTimers[name])
      delete eventTimers[name]
      dispatchHostEvent(name)
      return
    }
    if (eventTimers[name]) return
    eventTimers[name] = setTimeout(function () {
      delete eventTimers[name]
      if (D && D.hidden) return
      dispatchHostEvent(name)
    }, wait)
    if (eventTimers[name] && eventTimers[name].unref) eventTimers[name].unref()
  }
  if (D && typeof D.addEventListener === 'function') {
    D.addEventListener('visibilitychange', function () {
      if (D.hidden) return
      Object.keys(eventPending).forEach(function (name) {
        if (eventTimers[name]) return
        dispatchHostEvent(name)
      })
    })
  }

  // ------------------------------------------------------------------- theme
  var THEME_TOKEN_MAP = {
    '--bg-app': '--bg',
    '--bg-surface': '--card',
    '--bg-surface-2': '--card-2',
    '--bg-elevated': '--pill',
    '--bg-subtle': '--pill',
    '--text-primary': '--fg',
    '--text-secondary': '--fg-2',
    '--text-muted': '--muted',
    '--text-tertiary': '--faint',
    '--border': '--line',
    '--border-color': '--line',
    '--border-subtle': '--line-2',
    '--primary-from': '--accent',
    '--primary': '--accent',
    '--accent': '--accent',
    '--primary-soft': '--accent-soft',
    '--accent-soft': '--accent-soft',
    '--success': '--green',
    '--danger': '--red',
    '--error': '--red',
    '--warning': '--amber',
  }
  var currentTheme = (host && host.theme) || null
  function applyTheme(theme) {
    theme = theme || currentTheme
    if (!theme) return
    currentTheme = theme
    var mode = theme.mode === 'light' ? 'light' : 'dark'
    W.__kgThemeMode = mode
    var root = D && D.documentElement
    if (root) {
      try {
        root.dataset.theme = mode
        root.style.colorScheme = mode
      } catch (e) {
        /* ignore */
      }
      var tokens = theme.tokens || {}
      Object.keys(THEME_TOKEN_MAP).forEach(function (k) {
        var v = tokens[k]
        if (typeof v === 'string' && v) {
          try {
            root.style.setProperty(k, v)
            root.style.setProperty(THEME_TOKEN_MAP[k], v)
          } catch (e) {
            /* ignore */
          }
        }
      })
    }
  }
  if (host && typeof host.onTheme === 'function') {
    try {
      host.onTheme(function (theme) {
        applyTheme(theme)
        if (W.__kgAppEvents && typeof W.__kgAppEvents.theme === 'function') W.__kgAppEvents.theme(theme)
      })
    } catch (e) {
      /* ignore */
    }
  }

  // ------------------------------------------------------------------ locale
  function normalizeLocale(l) {
    if (typeof l !== 'string' || !l) return 'en'
    var low = l.toLowerCase()
    if (low.indexOf('zh') === 0) return 'zh'
    if (low.indexOf('en') === 0) return 'en'
    return 'en'
  }
  function applyLocale(l) {
    var loc = normalizeLocale(l)
    W.__kgLocale = loc
    if (W.bootPrefs) W.bootPrefs.locale = l || loc
    if (W.__kgAppEvents && typeof W.__kgAppEvents.locale === 'function') {
      try {
        W.__kgAppEvents.locale(loc)
      } catch (e) {
        /* ignore */
      }
    }
  }

  // --------------------------------------------------------------- uiState KV
  var PERSIST_PREFIXES = [
    'magpie.lastView',
    'magpie.nav',
    'magpie.sideWidth',
    'magpie.pluginTab',
    'magpie.usage',
    'magpie.led',
    'magpie.sess',
    'magpie.ctx',
    'magpie.mask',
    'magpie.routing',
    'magpie.saved',
    'magpie.gw',
    'magpie.sort.',
    'magpie.col',
    'magpie.table',
    'magpie.offProvidersOpen',
    'magpie.sseView',
    'magpie.quota',
    'magpie.plugin',
    'magpie.modelOrder',
    'magpie.favorites',
    'magpie.decideModel',
    'magpie.plainNames',
    'magpie.unheardWheels',
    'magpie.model',
    'magpie.flavor',
  ]
  var PERSIST_FORBIDDEN = /(secret|token|key|auth|password|cookie)/i
  function isWhitelisted(key) {
    if (typeof key !== 'string' || !key || key.length > 120) return false
    if (PERSIST_FORBIDDEN.test(key.replace(/^magpie\.(usage|pluginTab|model)/, ''))) return false
    for (var i = 0; i < PERSIST_PREFIXES.length; i++) {
      if (key === PERSIST_PREFIXES[i] || key.indexOf(PERSIST_PREFIXES[i]) === 0) return true
    }
    return false
  }

  var mem = Object.create(null)
  var persistTimers = Object.create(null)

  function persistKey(key, value) {
    if (!isWhitelisted(key)) return
    if (typeof value === 'string' && value.length > 8192) return
    if (persistTimers[key]) clearTimeout(persistTimers[key])
    persistTimers[key] = setTimeout(function () {
      delete persistTimers[key]
      var env = { key: key, value: value === undefined ? null : value }
      bridgeSend('uiState.set', env, 5000).catch(function () {
        droppedTotal++
      })
    }, 180)
    if (persistTimers[key] && persistTimers[key].unref) persistTimers[key].unref()
  }

  function makeStorage() {
    var s = {
      getItem: function (k) {
        k = String(k)
        return Object.prototype.hasOwnProperty.call(mem, k) ? mem[k] : null
      },
      setItem: function (k, v) {
        k = String(k)
        v = String(v)
        mem[k] = v
        persistKey(k, v)
      },
      removeItem: function (k) {
        k = String(k)
        delete mem[k]
        persistKey(k, undefined)
      },
      clear: function () {
        Object.keys(mem).forEach(function (k) {
          delete mem[k]
          persistKey(k, undefined)
        })
      },
      key: function (i) {
        var keys = Object.keys(mem)
        return i >= 0 && i < keys.length ? keys[i] : null
      },
    }
    Object.defineProperty(s, 'length', {
      get: function () {
        return Object.keys(mem).length
      },
    })
    return s
  }
  var storage = makeStorage()
  try {
    Object.defineProperty(W, 'localStorage', { configurable: true, enumerable: false, get: function () { return storage } })
  } catch (e) {
    try {
      W.localStorage = storage
    } catch (e2) {
      /* ignore */
    }
  }
  try {
    Object.defineProperty(W, 'sessionStorage', { configurable: true, enumerable: false, get: function () { return storage } })
  } catch (e) {
    /* ignore */
  }

  function hydrateUiState() {
    if (isMock) {
      var seed = mockState.uiState || {}
      Object.keys(seed).forEach(function (k) {
        if (typeof seed[k] === 'string') mem[k] = seed[k]
      })
      return Promise.resolve()
    }
    return bridgeSend('uiState.get', {}, 1200)
      .then(function (res) {
        var vals = res && typeof res === 'object' ? (res.values && typeof res.values === 'object' ? res.values : res) : null
        if (vals) {
          Object.keys(vals).forEach(function (k) {
            if (isWhitelisted(k) && vals[k] != null && !(k in mem)) mem[k] = String(vals[k])
          })
        }
      })
      .catch(function () {
        /* Tier 2 may not answer uiState yet: run with empty memory */
      })
      .then(function () {
        // one-time migration of the old console's state, best effort
        bridgeSend('migration', {}, 1500)
          .then(function (res) {
            var vals = res && res.values && typeof res.values === 'object' ? res.values : null
            if (vals) {
              Object.keys(vals).forEach(function (k) {
                if (isWhitelisted(k) && vals[k] != null && !(k in mem)) mem[k] = String(vals[k])
              })
            }
            return res
          })
          .catch(function () {})
      })
  }

  // ------------------------------------------------------------------- icons
  var iconCache = Object.create(null)
  var iconInflight = Object.create(null)
  // A placeholder stands in until the bridge answers (or forever in the mock).
  // Color logos get a tinted tile with the initial; mask icons (used as CSS
  // mask-image) need transparent ground with the glyph alone, since every
  // opaque pixel of a mask paints.
  function iconPlaceholder(name, mask) {
    var h = 0
    for (var i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) >>> 0
    var hue = h % 360
    var letter = (name.replace(/\.(svg|png)$/i, '').replace(/(^-|-$)/g, '') || '?').charAt(0).toUpperCase()
    var svg = mask
      ? '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><text x="12" y="17.5" text-anchor="middle" font-family="sans-serif" font-size="16" font-weight="700" fill="#000">' +
        letter +
        '</text></svg>'
      : '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" rx="6" fill="hsl(' +
        hue +
        ',45%,46%)"/><text x="12" y="16.5" text-anchor="middle" font-family="sans-serif" font-size="13" font-weight="700" fill="#fff">' +
        letter +
        '</text></svg>'
    return 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg)
  }
  function iconUrl(name, mask) {
    name = String(name || 'generic')
    var key = mask ? name + '|m' : name
    if (iconCache[key]) return Promise.resolve(iconCache[key])
    if (iconInflight[key]) return iconInflight[key]
    var params = mask ? { name: name, mask: true } : { name: name }
    var p = bridgeSend('icon', params, 8000)
      .then(function (res) {
        var url = typeof res === 'string' ? res : res && (res.url || res.dataUrl || res.icon)
        if (typeof url !== 'string' || !/^(data|blob):/i.test(url)) throw new Error('icon: unsupported url')
        iconCache[key] = url
        return url
      })
      .catch(function (e) {
        delete iconInflight[key]
        throw e
      })
    iconInflight[key] = p
    return p
  }
  function iconUrlSync(name) {
    return iconCache[name] || iconPlaceholder(String(name || 'generic'), false)
  }
  function iconMaskSync(name) {
    return iconCache[name + '|m'] || iconPlaceholder(String(name || 'generic'), true)
  }

  // ------------------------------------------------------------ external links
  var openedLinks = []
  function openExternal(url, mode) {
    url = String(url || '')
    openedLinks.push({ url: url, mode: mode || 'open', at: Date.now() })
    if (!url) return Promise.resolve({ opened: false, copied: false })
    if (isMock) {
      mockState.opened = openedLinks.slice(-20)
      return Promise.resolve({ opened: mode !== 'copy', copied: mode === 'copy' })
    }
    if (/^(javascript|data|file):/i.test(url)) return Promise.resolve({ opened: false, copied: false })
    return rpc('kettu.openExternal', { url: url, mode: mode === 'copy' ? 'copy' : 'open' }, { timeout: 15000 })
      .catch(function () {
        return bridgeSend('openExternal', { url: url, mode: mode || 'open' }, 8000)
      })
  }

  // -------------------------------------------------------------------- HTTP
  function buildQueryString(query) {
    if (!query) return ''
    if (typeof query === 'string') {
      var s = query.replace(/^\?/, '')
      return s ? '?' + s : ''
    }
    var parts = []
    Object.keys(query).forEach(function (k) {
      var v = query[k]
      if (v === undefined || v === null) return
      if (Array.isArray(v)) v.forEach(function (x) { parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(String(x))) })
      else parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(String(v)))
    })
    return parts.length ? '?' + parts.join('&') : ''
  }

  function makeResponse(status, headers, bodyText) {
    var hmap = Object.create(null)
    if (headers && typeof headers === 'object') {
      Object.keys(headers).forEach(function (k) {
        hmap[String(k).toLowerCase()] = String(headers[k])
      })
    }
    var text = bodyText === undefined || bodyText === null ? '' : String(bodyText)
    var jsonPromise = null
    return {
      ok: status >= 200 && status < 300,
      status: status,
      statusText: '',
      headers: {
        get: function (k) {
          var v = hmap[String(k).toLowerCase()]
          return v === undefined ? null : v
        },
        has: function (k) {
          return String(k).toLowerCase() in hmap
        },
        forEach: function (fn) {
          Object.keys(hmap).forEach(function (k) { fn(hmap[k], k) })
        },
      },
      text: function () {
        return Promise.resolve(text)
      },
      json: function () {
        if (!jsonPromise) jsonPromise = Promise.resolve().then(function () { return text ? JSON.parse(text) : null })
        return jsonPromise
      },
      arrayBuffer: function () {
        return Promise.resolve(new TextEncoder().encode(text).buffer)
      },
    }
  }

  function parseUrl(input) {
    var raw = typeof input === 'string' ? input : input && typeof input.url === 'string' ? input.url : String(input || '')
    raw = raw.trim()
    // Strip fragment (never sent)
    var hash = raw.indexOf('#')
    if (hash >= 0) raw = raw.slice(0, hash)
    if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(raw)) {
      if (/^https?:/i.test(raw)) {
        var origin = W.location && W.location.origin && W.location.origin !== 'null' ? W.location.origin : ''
        if (origin && raw.indexOf(origin + '/') === 0) raw = raw.slice(origin.length)
        else return null // external: the page has no network
      } else {
        return null
      }
    }
    var qIdx = raw.indexOf('?')
    var path = qIdx >= 0 ? raw.slice(0, qIdx) : raw
    var queryStr = qIdx >= 0 ? raw.slice(qIdx + 1) : ''
    if (path.charAt(0) !== '/') path = '/' + path.replace(/^\.\//, '')
    path = path.replace(/\/{2,}/g, '/')
    var query = {}
    if (queryStr) {
      queryStr.split('&').forEach(function (pair) {
        if (!pair) return
        var eq = pair.indexOf('=')
        var k = eq >= 0 ? pair.slice(0, eq) : pair
        var v = eq >= 0 ? pair.slice(eq + 1) : ''
        try {
          k = decodeURIComponent(k.replace(/\+/g, ' '))
          v = decodeURIComponent(v.replace(/\+/g, ' '))
        } catch (e) {
          /* keep raw */
        }
        if (k in query) {
          if (Array.isArray(query[k])) query[k].push(v)
          else query[k] = [query[k], v]
        } else query[k] = v
      })
    }
    return { path: path, query: query, queryStr: queryStr }
  }

  function headersToObject(h) {
    var out = {}
    if (!h) return out
    if (typeof h.forEach === 'function' && !Array.isArray(h) && typeof h.get === 'function') {
      h.forEach(function (v, k) { out[k] = String(v) })
      return out
    }
    Object.keys(h).forEach(function (k) { out[k] = String(h[k]) })
    return out
  }

  function reassembleChunks(meta, signal) {
    var transfer = meta.transfer
    var total = meta.chunks | 0
    var bytes = meta.bytes | 0
    var DONE = { done: true }
    // Seq numbers are 1-based (1..chunks). A host that numbers from 0 is
    // accepted too: the first attempt is retried from 0 when any seq fails.
    function fetchFrom(base) {
      var cursor = 0
      var parts = new Array(total)
      function worker() {
        if (signal && signal.aborted) return Promise.reject(abortError())
        var idx = cursor++
        if (idx >= total) return Promise.resolve(DONE)
        var s = base + idx
        return rpc('http.chunk', { transfer: transfer, seq: s }, { timeout: HTTP_TIMEOUT }).then(function (res) {
          var data = typeof res === 'string' ? res : res && (res.data !== undefined ? res.data : res.body !== undefined ? res.body : res.chunk)
          if (typeof data !== 'string') throw errFrom({ code: -32000, message: 'http.chunk returned no data for seq ' + s })
          parts[idx] = data
          return worker()
        })
      }
      var workers = []
      for (var w = 0; w < Math.min(4, total); w++) workers.push(worker())
      return Promise.all(workers).then(function () {
        return parts
      })
    }
    return fetchFrom(1)
      .catch(function (e) {
        if (signal && signal.aborted) throw e
        return fetchFrom(0)
      })
      .then(function (parts) {
        var body = parts.join('')
        if (bytes && typeof TextEncoder !== 'undefined') {
          try {
            var n = new TextEncoder().encode(body).length
            if (n !== bytes) W.console && W.console.warn && W.console.warn('[kettu-bridge] chunk bytes mismatch: expected ' + bytes + ', got ' + n)
          } catch (e) {
            /* ignore */
          }
        }
        return body
      })
  }

  function httpRequest(req, opts) {
    opts = opts || {}
    var method = String(opts.method || 'GET').toUpperCase()
    var params = { method: method, path: req.path }
    if (req.query && Object.keys(req.query).length) params.query = req.query
    if (opts.body !== undefined && opts.body !== null) params.body = typeof opts.body === 'string' ? opts.body : String(opts.body)
    if (opts.headers && Object.keys(opts.headers).length) params.headers = opts.headers
    var signal = opts.signal
    if (signal && signal.aborted) return Promise.reject(abortError())
    var call = rpc('http.request', params, { timeout: opts.timeout || HTTP_TIMEOUT })
    var raced = new Promise(function (resolve, reject) {
      if (!signal) return
      var onAbort = function () {
        reject(abortError())
      }
      try {
        signal.addEventListener('abort', onAbort, { once: true })
      } catch (e) {
        /* ignore */
      }
      call.then(
        function (v) {
          try { signal.removeEventListener('abort', onAbort) } catch (e) {}
          resolve(v)
        },
        function (e) {
          try { signal.removeEventListener('abort', onAbort) } catch (e) {}
          reject(e)
        },
      )
    })
    if (signal) return raced.then(function (res) { return normalizeHttpResult(res, signal) })
    return call.then(function (res) { return normalizeHttpResult(res, null) })
  }

  function normalizeHttpResult(res, signal) {
    if (res && typeof res === 'object' && res.chunked) {
      return reassembleChunks(res, signal).then(function (body) {
        return { status: res.status || 200, headers: res.headers || {}, body: body }
      })
    }
    if (typeof res === 'string') return { status: 200, headers: {}, body: res }
    if (!res || typeof res !== 'object') return { status: 200, headers: {}, body: '' }
    var body = res.body
    if (body === undefined || body === null) body = res.data !== undefined ? res.data : ''
    if (typeof body !== 'string') {
      // Some servers hand back an already parsed object: re-encode for text().
      try {
        body = JSON.stringify(body)
      } catch (e) {
        body = String(body)
      }
    }
    return { status: typeof res.status === 'number' ? res.status : 200, headers: res.headers || {}, body: body }
  }

  function jsonResponse(status, obj) {
    return makeResponse(status || 200, { 'content-type': 'application/json' }, JSON.stringify(obj === undefined ? null : obj))
  }

  function interceptLocally(method, req, opts) {
    var p = req.path
    if (p === '/api/copy' && method === 'POST') {
      var text = ''
      try {
        var parsed = JSON.parse(opts.body || '{}')
        text = typeof parsed.text === 'string' ? parsed.text : ''
      } catch (e) {
        /* ignore */
      }
      var nav = W.navigator
      if (nav && nav.clipboard && typeof nav.clipboard.writeText === 'function') {
        return nav.clipboard.writeText(text).then(function () { return jsonResponse(200, { ok: true }) }, function () { return jsonResponse(200, { ok: false }) })
      }
      return Promise.resolve(jsonResponse(200, { ok: false }))
    }
    if (p === '/api/open' && method === 'POST') {
      var url = ''
      try {
        var body = JSON.parse(opts.body || '{}')
        url = typeof body.url === 'string' ? body.url : ''
      } catch (e) {
        /* ignore */
      }
      return openExternal(url, 'open').then(function () { return makeResponse(200, { 'content-type': 'application/json' }, 'null') })
    }
    if (p === '/api/page-away') return Promise.resolve(makeResponse(204, {}, ''))
    return null
  }

  function fetchShim(input, init) {
    init = init || {}
    var req = parseUrl(input)
    if (!req) {
      return Promise.reject(new TypeError('Kettu page: network access to external URLs is disabled'))
    }
    var method = String(init.method || 'GET').toUpperCase()
    var opts = {
      method: method,
      body: init.body,
      headers: headersToObject(init.headers),
      signal: init.signal || null,
    }
    var local = interceptLocally(method, req, opts)
    if (local) return local.then(function (r) { return r })
    var run = isMock ? mockHttp(req, opts) : httpRequest(req, opts).then(function (r) { return r }, function (e) {
      // Tier 2 / gateway failure: surface as an HTTP error response so the
      // pages' own error handling says what happened.
      return { status: 502, headers: { 'content-type': 'text/plain' }, body: (e && e.message) || 'Request failed' }
    })
    return run.then(function (r) { return makeResponse(r.status, r.headers, r.body) })
  }

  // -------------------------------------------------------------- mock host
  var mockState = {
    uiState: (GOLDEN.uiState && typeof GOLDEN.uiState === 'object' && clone(GOLDEN.uiState)) || {},
    opened: [],
    traceDelay: typeof W.__kgTraceDelay === 'number' ? W.__kgTraceDelay : 1200,
    calls: [],
    settings: null,
    builtins: null,
    providers: null,
    groups: null,
  }
  var traceTimer = null

  function golden(key, fallback) {
    if (key in GOLDEN) return clone(GOLDEN[key])
    return fallback
  }

  function mockHttp(req, opts) {
    var p = req.path
    var method = opts.method || 'GET'
    var q = req.query || {}
    mockState.calls.push(method + ' ' + p + (req.queryStr ? '?' + req.queryStr : ''))

    if (p === '/api/state') {
      if (q.last === '1') return Promise.resolve({ status: 200, headers: {}, body: JSON.stringify(golden('state?last', golden('state', {}))) })
      return Promise.resolve({ status: 200, headers: {}, body: JSON.stringify(golden('state', {})) })
    }
    if (p === '/api/settings') {
      if (method === 'POST') {
        var cur = mockState.settings || golden('settings', {})
        try {
          var patch = JSON.parse(opts.body || '{}')
          Object.keys(patch).forEach(function (k) { cur[k] = patch[k] })
        } catch (e) {}
        mockState.settings = cur
        return Promise.resolve({ status: 200, headers: {}, body: JSON.stringify(cur) })
      }
      if (!mockState.settings) mockState.settings = golden('settings', golden('state', {}).settings || {})
      return Promise.resolve({ status: 200, headers: {}, body: JSON.stringify(mockState.settings) })
    }
    if (p.indexOf('/api/settings/') === 0 && method === 'POST') return mockSettingsAction(p.slice('/api/settings/'.length), opts)
    if (p === '/api/providers') {
      if (!mockState.providers) mockState.providers = golden('providers', { providers: [], presets: [], excluded: [], gateway: {}, plugins: [] })
      return Promise.resolve({ status: 200, headers: {}, body: JSON.stringify(mockState.providers) })
    }
    if (p === '/api/providers/arrange' && method === 'POST') return jsonRes(mockState.providers || golden('providers', {}))
    if (p === '/api/groups') {
      if (!mockState.groups) mockState.groups = golden('groups', { groups: [], models: [] })
      return Promise.resolve({ status: 200, headers: {}, body: JSON.stringify(mockState.groups) })
    }
    if (p === '/api/groups/preview' || p === '/api/groups/plan' || p === '/api/groups/history' || p === '/api/groups/savings' || p === '/api/groups/saved') return jsonRes(golden(p.slice(5), {}))
    if (p === '/api/gateway/trace') {
      var trace = golden('gateway-trace', { mine: true, routes: [], seq: 0, ids: [], totals: {}, now: Date.now(), by: { pid: 1 } })
      trace.now = Date.now()
      if (q.wait === '1' && mockState.traceDelay > 0) {
        return new Promise(function (resolve) {
          traceTimer = setTimeout(function () { resolve(rawJson(trace)) }, mockState.traceDelay)
        })
      }
      return Promise.resolve(rawJson(trace))
    }
    if (p === '/api/gateway/call') return jsonRes(golden('gateway-call', { body: '', response: '' }))
    if (p === '/api/usage') {
      var period = q.period || 'today'
      var u = golden('usage?period=' + period, null)
      if (!u) u = golden('usage', { calls: 0 })
      return jsonRes(u)
    }
    if (p === '/api/usage/requests') return mockLedger(q)
    if (p === '/api/usage/heatmap') return jsonRes(golden('usage/heatmap', {}))
    if (p === '/api/usage/traffic') return jsonRes(golden('usage/traffic', {}))
    if (p === '/api/usage/mcp') return jsonRes(golden('usage/mcp', {}))
    if (p === '/api/usage/quotas') return jsonRes(golden('usage-quotas', []))
    if (p === '/api/usage/quotas/history') return jsonRes(golden('usage-quotas-history', { days: [] }))
    if (p === '/api/usage/groups') return jsonRes(golden('usage-groups', {}))
    if (p === '/api/usage/checkins/off') return jsonRes(golden('usage/checkins/off', []))
    if (p === '/api/usage/requests/content') return jsonRes(golden('usage/request-content', { body: '' }))
    if (p === '/api/masking/summary') {
      var sum = golden('masking-summary', { days: [], kinds: [], agents: [], providers: [], values: [], checked: [], by: {}, n: 0, distinct: 0, requests: 0 })
      if (q.days && q.days !== '7') {
        var alt = golden('masking-summary?days=' + q.days, null)
        if (alt) sum = alt
      }
      return jsonRes(sum)
    }
    if (p === '/api/masking/records') return mockMaskRecords(q)
    if (p === '/api/masking/record') return mockMaskRecord(q)
    if (p === '/api/masking/seen') return jsonRes(golden('masking-seen', { values: golden('masking-summary', {}).values || [] }))
    if (p === '/api/masking/sent') return jsonRes(golden('masking-sent', { body: '' }))
    if (p.indexOf('/api/masking/') === 0) return jsonRes(golden(p.slice(5), {}))
    if (p === '/api/plugins') return jsonRes(golden('plugins', { plugins: [] }))
    if (p === '/api/plugins/listings') return jsonRes(golden('plugins-listings', { listings: [] }))
    if (p === '/api/plugins/github') return jsonRes(golden('plugins-github', { repos: [] }))
    if (p === '/api/plugins/builtin') {
      if (method === 'POST') return mockBuiltinAction(opts)
      if (!mockState.builtins) mockState.builtins = golden('plugins-builtin', [])
      return jsonRes(mockState.builtins)
    }
    if (p === '/api/plugins/npm') return jsonRes(golden('plugins-npm', { list: [] }))
    if (p === '/api/plugins/counts') return jsonRes(golden('plugins-counts', {}))
    if (p === '/api/plugins/updates') return jsonRes(golden('plugins-updates', {}))
    if (p === '/api/plugin-pages') return jsonRes(golden('plugin-pages', []))
    if (p === '/api/plugin-panels') return jsonRes(golden('plugin-panels', []))
    if (p === '/api/whatsnew') return jsonRes(golden('whatsnew', {}))
    if (p === '/api/update') return jsonRes(golden('update', {}))
    if (p === '/api/usage/quotas/refresh' && method === 'POST') return jsonRes(golden('usage-quotas', []))
    if (p === '/api/sessions/reads' && method === 'POST') return jsonRes(golden('sessions/reads', {}))
    if (p === '/api/sessions/reads') return jsonRes(golden('sessions/reads', {}))
    if (p === '/api/sessions') return jsonRes(golden('sessions', { sessions: [] }))
    if (p === '/api/sessions/stats') return jsonRes(golden('sessions-stats', { from: '', to: '', days: [], agents: {}, keys: [] }))
    if (p === '/api/sessions/overview') return jsonRes(golden('sessions-overview', {}))
    if (p === '/api/caller-keys' && method === 'POST') return jsonRes(golden('caller-keys', []))
    if (p === '/api/caller-keys') return jsonRes(golden('caller-keys', []))
    if (p === '/api/context') return jsonRes(golden('context', { days: Number(q.days) || 7, agents: [], sessions: [] }))
    if (p === '/api/tune') return jsonRes(golden('tune', { days: Number(q.days) || 7, gateway: false, agents: [] }))
    if (p === '/api/upstream') return jsonRes(golden('upstream', {}))
    if (p === '/api/import/icon' && method === 'POST') return jsonRes({ ok: false, detail: 'mock' })
    if (p === '/api/icons/url' || p === '/api/icons/favicon') return jsonRes({ icon: '' })
    if (p === '/api/providers/delete' && method === 'POST') return jsonRes(mockState.providers || golden('providers', {}))
    if (p === '/api/index.html' || p === '/' || p === '/boot.js') return jsonRes({})
    if (p.indexOf('/api/') !== 0) return Promise.resolve({ status: 404, headers: {}, body: 'not found' })
    if (method === 'POST') return jsonRes(golden(p.slice(5), {}))
    if (p.slice(5) in GOLDEN) return jsonRes(golden(p.slice(5)))
    return jsonRes({})
  }

  function rawJson(obj) {
    return { status: 200, headers: { 'content-type': 'application/json' }, body: JSON.stringify(obj) }
  }
  function jsonRes(obj, status) {
    return Promise.resolve(rawJson(obj, status))
  }

  function mockSettingsAction(action, opts) {
    var cur = mockState.settings || golden('settings', {})
    var body = {}
    try {
      body = JSON.parse(opts.body || '{}')
    } catch (e) {}
    if (action === 'port' && body.port) cur.port = body.port
    if (action === 'lan') cur.lan = !!body.on
    if (action === 'cors' && Array.isArray(body.origins)) cur.corsOrigins = body.origins
    if (action === 'allowips' && Array.isArray(body.ips)) cur.allowIPs = body.ips
    if (action === 'redact-route') cur.redactRouteTo = body.model || ''
    if (action === 'redact-allow' && Array.isArray(body.allow)) cur.redactAllow = body.allow
    if (action === 'redact-rules' && Array.isArray(body.rules)) cur.redactRules = body.rules
    if (action === 'redact-actions' && Array.isArray(body.actions)) cur.redactActions = body.actions
    if (/^(redact|bare|mask|plain|quota|group|gateway|timezone|daystart)/.test(action)) {
      Object.keys(body).forEach(function (k) { cur[k] = body[k] })
    }
    mockState.settings = cur
    if (action === 'port') return jsonRes(Object.assign({}, cur, { settings: cur, port: { moved: [] } }))
    return jsonRes(cur)
  }

  function mockBuiltinAction(opts) {
    var body = {}
    try {
      body = JSON.parse(opts.body || '{}')
    } catch (e) {}
    if (!mockState.builtins) mockState.builtins = golden('plugins-builtin', [])
    mockState.builtins = (mockState.builtins || []).map(function (b) {
      if (b.id !== body.id) return b
      var next = Object.assign({}, b)
      if ('on' in body) next.on = !!body.on
      if (body.config && typeof body.config === 'object') next.config = Object.assign({}, next.config || {}, body.config)
      return next
    })
    return jsonRes(mockState.builtins)
  }

  function mockMaskRecords(q) {
    var all = golden('masking-records', { records: [], more: false })
    var list = Array.isArray(all) ? all : all.records || []
    var before = Number(q.before || 0)
    var limit = Math.min(Math.max(Number(q.limit || 40), 1), 200)
    var filtered = list
    if (before) filtered = filtered.filter(function (r) { return Number(r.key) < before })
    if (q.agent) filtered = filtered.filter(function (r) { return r.agent === q.agent })
    if (q.provider) filtered = filtered.filter(function (r) { return r.provider === q.provider })
    if (q.kind) {
      var kinds = String(q.kind).split(',')
      filtered = filtered.filter(function (r) {
        return (r.values || []).some(function (v) { return kinds.indexOf(v.k) >= 0 })
      })
    }
    if (q.by) filtered = filtered.filter(function (r) { return (r.values || []).some(function (v) { return v.b === q.by }) })
    var page = filtered.slice(0, limit)
    return jsonRes({ records: page, more: filtered.length > page.length })
  }
  function mockMaskRecord(q) {
    var all = golden('masking-records', { records: [] })
    var list = Array.isArray(all) ? all : all.records || []
    var rec = list.find(function (r) { return String(r.key) === String(q.key) }) || null
    if (!rec) return Promise.resolve({ status: 404, headers: {}, body: 'not found' })
    return jsonRes(rec)
  }

  function mockLedger(q) {
    var fixture = golden('usage-requests', { rows: [], total: 0, offset: 0, bucket: 'day', series: [], by: {}, agents: [], providers: [] })
    var rows = fixture.rows || []
    var offset = Math.max(0, Number(q.offset || 0))
    var limit = Math.min(Math.max(Number(q.limit || 50), 1), 200)
    var out = Object.assign({}, fixture)
    out.rows = rows.slice(offset, offset + limit)
    out.offset = offset
    out.total = fixture.total !== undefined ? fixture.total : rows.length
    return jsonRes(out)
  }

  function mockIcon(name, mask) {
    // A letter monogram stands in for every brand, so the dev UI reads well
    // without bundling any icon assets (the real host answers through bridge.icon).
    return Promise.resolve(iconPlaceholder(String(name || ''), !!mask))
  }

  function mockReceive(env) {
    if (!env || typeof env !== 'object') return
    if (env.type === 'rpc') {
      if (env.method === 'http.request') {
        var req = parseUrl(env.params && env.params.path || '/')
        var q = Object.assign({}, (env.params && env.params.query) || {})
        var qs = buildQueryString(q).replace(/^\?/, '')
        mockHttp({ path: req ? req.path : '/api/', query: q, queryStr: qs }, { method: (env.params && env.params.method) || 'GET', body: env.params && env.params.body })
          .then(function (r) {
            onHostMessage({ type: 'rpc.result', reqId: env.reqId, ok: true, result: r })
          })
          .catch(function (e) {
            onHostMessage({ type: 'rpc.result', reqId: env.reqId, ok: false, error: { code: -32000, message: String((e && e.message) || e) } })
          })
        return
      }
      if (env.method === 'http.chunk') {
        onHostMessage({ type: 'rpc.result', reqId: env.reqId, ok: false, error: { code: -32601, message: 'mock has no chunk transfers' } })
        return
      }
      if (env.method === 'kettu.exportInfo' || env.method === 'kettu.openExternal' || env.method === 'kettu.syncRegisteredProvider' || env.method === 'kettu.importProvidersDraft') {
        mockBridgeMethod(env.method.replace(/^kettu\./, ''), env.params).then(function (result) {
          onHostMessage({ type: 'rpc.result', reqId: env.reqId, ok: true, result: result })
        })
        return
      }
      onHostMessage({ type: 'rpc.result', reqId: env.reqId, ok: false, error: { code: -32601, message: 'mock: unknown method ' + env.method } })
      return
    }
    if (env.type === 'bridge') {
      mockBridgeMethod(env.method, env.params).then(function (result) {
        onHostMessage({ type: 'bridge.result', reqId: env.reqId, ok: true, result: result })
      }, function (e) {
        onHostMessage({ type: 'bridge.result', reqId: env.reqId, ok: false, error: { code: -32000, message: String((e && e.message) || e) } })
      })
    }
  }

  function mockBridgeMethod(method, params) {
    params = params || {}
    if (method === 'uiState.get') return Promise.resolve({ values: clone(mockState.uiState) })
    if (method === 'uiState.set') {
      if (params.value === null || params.value === undefined) delete mockState.uiState[params.key]
      else mockState.uiState[params.key] = String(params.value)
      return Promise.resolve({ saved: true })
    }
    if (method === 'icon') return mockIcon(params.name, params.mask).then(function (url) { return { url: url } })
    if (method === 'migration') return Promise.resolve({ migrated: false, values: {} })
    if (method === 'loopbackKey') return Promise.resolve({ key: 'sk-kgw-mock-loopback-key' })
    if (method === 'exportInfo') {
      var proto = params.protocol || 'anthropic'
      return Promise.resolve({
        provider: {
          id: 'kettu-gateway-' + proto,
          name: 'Kettu Gateway',
          protocol: proto,
          baseUrl: 'http://127.0.0.1:18425',
          models: [{ id: 'group/main', name: 'Main Group', contextWindow: 200000, reasoning: true }],
          keySetting: 'loopbackKey',
          auth: 'bearer',
        },
        loopbackKey: 'sk-kgw-mock-loopback-key',
      })
    }
    if (method === 'openExternal') return openExternal(params.url, params.mode).then(function (r) { return r })
    if (method === 'syncRegisteredProvider') return Promise.resolve({ synced: false, needsLoopbackKey: false, syncedMock: true })
    if (method === 'importProvidersDraft') return Promise.resolve({ drafts: [] })
    return Promise.reject(new Error('mock: unknown bridge method ' + method))
  }

  // ---------------------------------------------------------- platform guards
  // External links never navigate the page: they go through Tier 2.
  W.open = function (url) {
    openExternal(url, 'open').catch(function () {})
    return null
  }
  W.fetch = fetchShim
  // history.replaceState throws in opaque-origin documents (file:, srcdoc);
  // navigation state is kept in uiState instead.
  if (W.history && typeof W.history.replaceState === 'function') {
    var realReplace = W.history.replaceState.bind(W.history)
    var realPush = W.history.pushState.bind(W.history)
    W.history.replaceState = function () {
      try {
        realReplace.apply(null, arguments)
      } catch (e) {
        /* opaque origin: ignore */
      }
    }
    W.history.pushState = function () {
      try {
        realPush.apply(null, arguments)
      } catch (e) {
        /* opaque origin: ignore */
      }
    }
  }
  // Visibility-aware intervals: callbacks do not run while the document is
  // hidden (zero DOM writes on hidden pages); they resume on return.
  var realSetInterval = W.setInterval
  if (typeof realSetInterval === 'function') {
    W.setInterval = function (fn, ms) {
      var args = Array.prototype.slice.call(arguments, 2)
      return realSetInterval(function () {
        if (D && D.hidden) return
        try {
          fn.apply(null, args)
        } catch (e) {
          if (W.console && W.console.error) W.console.error(e)
        }
      }, ms)
    }
  }

  // ------------------------------------------------------------- boot bridge
  W.bootPrefs = W.bootPrefs || {}
  var bootPrefs = W.bootPrefs
  bootPrefs.web = true
  bootPrefs.version = bootPrefs.version || '0.1.7638'
  bootPrefs.pluginConfig = bootPrefs.pluginConfig || {}
  bootPrefs.featuresOff = bootPrefs.featuresOff || []
  bootPrefs.useForHidden = bootPrefs.useForHidden || []
  if (host && host.locale) bootPrefs.locale = host.locale
  applyTheme(currentTheme)

  function ready() {
    return hydrateUiState().then(function () {
      applyTheme(currentTheme)
      return true
    })
  }

  W.__kgBridge = {
    isMock: isMock,
    ready: ready,
    rpc: rpc,
    bridge: bridgeSend,
    fetch: fetchShim,
    httpRequest: httpRequest,
    openExternal: openExternal,
    iconUrl: iconUrl,
    iconUrlSync: iconUrlSync,
    iconMaskSync: iconMaskSync,
    iconPlaceholder: iconPlaceholder,
    uiStateGet: function (key) {
      return bridgeSend('uiState.get', key ? { key: key } : {}, 8000)
    },
    uiStateSet: function (key, value) {
      return bridgeSend('uiState.set', { key: key, value: value }, 8000)
    },
    exportInfo: function (protocol) {
      return rpc('kettu.exportInfo', { protocol: protocol || 'anthropic' }, { timeout: 15000 })
    },
    loopbackKey: function () {
      return bridgeSend('loopbackKey', {}, 5000)
    },
    migration: function () {
      return bridgeSend('migration', {}, 5000)
    },
    storage: storage,
    isWhitelisted: isWhitelisted,
    emitEvent: function (name, data) {
      handleHostEvent(name, data)
    },
    stats: function () {
      return {
        sent: sentTimes.slice(),
        sentTotal: sentTotal,
        queued: sendQueue.length,
        dropped: droppedTotal,
        mockCalls: isMock ? mockState.calls.slice() : null,
      }
    },
    mock: isMock
      ? {
          state: mockState,
          golden: GOLDEN,
          setTraceDelay: function (ms) {
            mockState.traceDelay = ms
          },
        }
      : null,
    __onHostMessage: onHostMessage,
    RATE_MAX_PER_WINDOW: RATE_MAX_PER_WINDOW,
    CHUNK_LIMIT: CHUNK_LIMIT,
  }
})()

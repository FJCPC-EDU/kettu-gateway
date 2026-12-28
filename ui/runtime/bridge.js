/* The single-file console's only transport: window.kettu (KettuPage).
 * Browser and DOM tests install a separate host before loading this script.
 * Never install a Trusted Types policy: HTML checks belong to the host.
 */
(function () {
  'use strict'
  const W = window
  const D = W.document
  let host = W.kettu
  const missing = () => new Error('无法连接 Kettu：缺少 window.kettu 页面桥。Kettu page bridge unavailable.')
  const RATE_WINDOW_MS = 1000
  const RATE_MAX_PER_WINDOW = 48 // Kettu: 50 messages/s and at most 100 waiting
  const HTTP_TIMEOUT = 60000
  const CHUNK_LIMIT = 700 * 1024

  function errFrom(obj) {
    const e = new Error((obj && typeof obj.message === 'string' && obj.message) || 'Request failed')
    if (obj && typeof obj.code === 'number') e.code = obj.code
    if (obj && obj.data !== undefined) e.data = obj.data
    if (obj && typeof obj.status === 'number') e.status = obj.status
    return e
  }
  function abortError() {
    const e = new Error('The operation was aborted')
    e.name = 'AbortError'
    e.code = 20
    return e
  }
  function bytes(s) {
    return typeof Blob === 'function' ? new Blob([s]).size : new TextEncoder().encode(s).length
  }

  // Only the imported application's clock is paused. Host functions and RPC
  // deadlines keep their own native timers. A repeating job never catches up
  // missed ticks; a one-shot (e.g. search) keeps its deadline and cancel id.
  const jobs = new Map()
  let nextJob = 0
  function arm(job) {
    if (D.hidden || job.native != null) return
    const run = () => {
      if (!job.repeat) job.native = null
      if (D.hidden || !jobs.has(job.id)) return
      if (!job.repeat) jobs.delete(job.id)
      job.fn.apply(W, job.args)
    }
    job.native = job.repeat ? W.setInterval(run, job.ms) : W.setTimeout(run, Math.max(0, job.due - Date.now()))
  }
  function schedule(repeat, fn, ms = 0, ...args) {
    const job = { id: ++nextJob, repeat, fn, ms, args, due: Date.now() + Number(ms) }
    jobs.set(job.id, job)
    arm(job)
    return job.id
  }
  function stop(job) {
    if (job.repeat) W.clearInterval(job.native)
    else W.clearTimeout(job.native)
    job.native = null
  }
  function cancel(id) {
    const job = jobs.get(id)
    if (job) { stop(job); jobs.delete(id) }
  }
  const timers = {
    setTimeout: schedule.bind(null, false), clearTimeout: cancel,
    setInterval: schedule.bind(null, true), clearInterval: cancel,
  }
  const deliveries = []
  function whenVisible(fn) {
    if (D.hidden) deliveries.push(fn)
    else fn()
  }

  // Send as many FIFO entries as fit rather than arming a timer per message.
  // Deadlines include queue time. Do not retain its
  // payload while waiting for a reply (in particular large POST bodies).
  const sent = [], queue = [], pending = new Map(), reads = new Map()
  const pageId = Math.random().toString(36).slice(2) + '-'
  let seq = 0, sentTotal = 0, droppedTotal = 0, sentBytes = 0, wake = 0, flushing = false
  function flushQueue() {
    if (flushing || wake || !queue.length) return
    flushing = true
    try {
      while (queue.length && (queue[0].message.type === 'cancel' || (pending.size < 64 && !D.hidden))) {
        const now = Date.now()
        while (sent.length && now - sent[0].at >= RATE_WINDOW_MS) sentBytes -= sent.shift().bytes
        const item = queue[0]
        if (sent.length >= RATE_MAX_PER_WINDOW || sentBytes + item.bytes > 4000000) {
          wake = setTimeout(() => { wake = 0; flushQueue() }, RATE_WINDOW_MS - (now - sent[0].at) + 4)
          break
        }
        queue.shift()
        const { reqId, type } = item.message
        sent.push({ at: now, bytes: item.bytes })
        sentBytes += item.bytes
        sentTotal++
        if (type === 'cancel') {
          try { host.postMessage(item.message) } catch { /* native timeout still applies */ }
          continue
        }
        const message = item.message
        item.message = null
        pending.set(reqId, item)
        try { host.postMessage(message) } catch (e) { settle(reqId, false, e) }
      }
    } finally { flushing = false }
  }
  function send(type, method, params = {}, timeout, signal) {
    return new Promise((resolve, reject) => {
      if (!host) return reject(missing())
      const reqId = (type === 'rpc' ? 'kg-' : 'kgb-') + pageId + ++seq
      const message = { type, reqId, method, params }
      const text = JSON.stringify(message)
      // For small envelopes a UTF-8 upper bound avoids allocating a byte buffer.
      const size = text.length < 4096 ? text.length * 3 : bytes(text)
      if (size > 1000000) return reject(new Error('Kettu: message exceeds 1 MB'))
      if (signal?.aborted) return reject(abortError())
      const item = { message, bytes: size, resolve, reject, signal }
      function stopRequest(error) {
        const index = queue.indexOf(item)
        if (index >= 0) queue.splice(index, 1)
        else if (pending.delete(reqId)) {
          queue.unshift({ message: { type: 'cancel', reqId }, bytes: 192 })
        } else return
        clearTimeout(item.timer)
        signal?.removeEventListener('abort', item.abort)
        flushQueue()
        if (error.name === 'AbortError') reject(error)
        else whenVisible(() => reject(error))
      }
      item.abort = () => stopRequest(abortError())
      signal?.addEventListener('abort', item.abort, { once: true })
      item.timer = setTimeout(() => stopRequest(errFrom({ code: -32000, message: (type === 'rpc' ? 'RPC' : 'bridge') + ' timeout: ' + method })), timeout)
      item.timer.unref?.()
      queue.push(item)
      flushQueue()
    })
  }
  function rpc(method, params, opts) {
    return send('rpc', method, params, opts?.timeout ?? 30000, opts?.signal)
  }
  function bridgeSend(method, params, timeoutMs = 8000) {
    return send('bridge', method, params, timeoutMs)
  }
  function settle(id, ok, value) {
    const entry = pending.get(id)
    if (!entry) return
    pending.delete(id)
    clearTimeout(entry.timer)
    entry.signal?.removeEventListener('abort', entry.abort)
    // A reply is received now, even in the background. The page continuations
    // may touch the DOM, so release them once, in order, on return.
    whenVisible(() => ok ? entry.resolve(value) : entry.reject(errFrom(value)))
    flushQueue()
  }

  // A same-address restart can fall entirely between two 500 ms native samples.
  // Only a stopped boot snapshot needs a second read; later changes use events.
  let stopListenerProbe
  function checkListener(apply) {
    const probe = new AbortController()
    const { signal } = probe
    let retry
    function stop() {
      timers.clearTimeout(retry)
      W.removeEventListener('pagehide', onHide)
      stopListenerProbe = null
      probe.abort()
    }
    function onHide(event) { if (!event.persisted) stop() }
    stopListenerProbe?.()
    stopListenerProbe = stop
    W.addEventListener('pagehide', onHide)
    async function read() {
      try {
        const state = await rpc('gateway.status', {}, { signal })
        if (signal.aborted) return
        apply(state)
        // New hosts broadcast recovery even when this panel is suspended.
        if (!retry && state?.running === false && !state.hostRecheck) {
          retry = timers.setTimeout(read, 600)
          return
        }
      } catch { /* a status failure is not evidence that the listener stopped */ }
      if (!signal.aborted) stop()
    }
    read()
  }

  // Incoming snapshots are replaceable. Control replies above never are.
  const eventPending = new Map(), eventLast = new Map(), eventTimers = new Map()
  function dispatchHostEvent(name) {
    const data = eventPending.get(name)
    eventPending.delete(name)
    eventLast.set(name, Date.now())
    try {
      const handler = W.__kgAppEvents?.[name]
      if (handler) handler(data)
      else if (name === 'state') W.load?.(true)
    } catch (e) { W.console.error('[kettu-bridge] event ' + name, e) }
  }
  function handleHostEvent(name, data) {
    if (name === 'gateway.state' || name === 'event.gateway.state') name = 'state'
    if (name === 'plugins.install') name = 'plugin.install'
    if (name !== 'state' && name !== 'usage' && name !== 'plugin.install') return
    // Invalidate the older request on receipt, even for a coalesced or hidden event.
    if (name === 'state' && typeof data?.running === 'boolean') stopListenerProbe?.()
    reads.clear()
    eventPending.set(name, data)
    if (D.hidden || eventTimers.has(name)) return
    const wait = 100 - (Date.now() - (eventLast.get(name) || 0))
    if (wait <= 0) return dispatchHostEvent(name)
    const timer = setTimeout(() => {
      eventTimers.delete(name)
      if (!D.hidden) dispatchHostEvent(name)
    }, wait)
    timer.unref?.()
    eventTimers.set(name, timer)
  }
  function onHostMessage(raw) {
    const msg = raw?.message && !raw.type ? raw.message : raw
    if (!msg || typeof msg !== 'object') return
    if (msg.type === 'rpc.result' || msg.type === 'bridge.result') {
      settle(String(msg.reqId), msg.ok, msg.ok ? msg.result : msg.error)
    } else if (msg.event) handleHostEvent(msg.event, msg.data === undefined ? msg.payload : msg.data)
  }

  const THEME_TOKEN_MAP = {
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
  let nextTheme, nextLocale
  function applyTheme(theme) {
    if (!theme) return
    if (D.hidden) { nextTheme = theme; return }
    nextTheme = null
    const mode = theme.mode === 'light' ? 'light' : 'dark'
    W.__kgThemeMode = mode
    const root = D.documentElement
    root.dataset.theme = mode
    root.style.colorScheme = mode
    for (const [k, dest] of Object.entries(THEME_TOKEN_MAP)) {
      const v = theme.tokens?.[k]
      if (typeof v === 'string' && v) {
        root.style.setProperty(k, v)
        root.style.setProperty(dest, v)
      }
    }
    W.__kgAppEvents?.theme?.(theme)
  }
  function applyLocale(l) {
    if (D.hidden) { nextLocale = l; return }
    nextLocale = null
    const loc = /^zh/i.test(l) ? 'zh' : 'en'
    W.__kgLocale = loc
    W.bootPrefs.locale = l || loc
    W.__kgAppEvents?.locale?.(loc)
  }
  D.addEventListener('visibilitychange', () => {
    if (D.hidden) {
      if (queue[0]?.message.type !== 'cancel') {
        clearTimeout(wake)
        wake = 0
      }
      for (const id of eventTimers.values()) clearTimeout(id)
      eventTimers.clear()
      for (const job of jobs.values()) stop(job)
      return
    }
    if (nextTheme) applyTheme(nextTheme)
    if (nextLocale) applyLocale(nextLocale)
    for (const job of jobs.values()) arm(job)
    for (const deliver of deliveries.splice(0)) deliver()
    for (const name of eventPending.keys()) handleHostEvent(name, eventPending.get(name))
    flushQueue()
  })

  // --------------------------------------------------------------- uiState KV
  const PERSIST_PREFIXES = [
    'magpie.lastView', 'magpie.nav', 'magpie.sideWidth', 'magpie.pluginTab',
    'magpie.usage', 'magpie.led', 'magpie.sess', 'magpie.ctx', 'magpie.mask',
    'magpie.routing', 'magpie.saved', 'magpie.gw', 'magpie.sort.', 'magpie.col',
    'magpie.table', 'magpie.offProvidersOpen', 'magpie.sseView', 'magpie.quota',
    'magpie.plugin', 'magpie.modelOrder', 'magpie.favorites', 'magpie.decideModel',
    'magpie.plainNames', 'magpie.unheardWheels', 'magpie.model', 'magpie.flavor',
  ]
  const PERSIST_FORBIDDEN = /(secret|token|key|auth|password|cookie)/i
  function isWhitelisted(key) {
    if (typeof key !== 'string' || !key || key.length > 120) return false
    if (PERSIST_FORBIDDEN.test(key.replace(/^magpie\.(usage|pluginTab|model)/, ''))) return false
    return PERSIST_PREFIXES.some(prefix => key.startsWith(prefix))
  }
  const mem = Object.create(null), persistTimers = new Map()
  function persistKey(key, value) {
    if (!isWhitelisted(key)) return
    timers.clearTimeout(persistTimers.get(key))
    persistTimers.delete(key)
    if (typeof value === 'string' && value.length > 8192) return
    persistTimers.set(key, timers.setTimeout(() => {
      persistTimers.delete(key)
      bridgeSend('uiState.set', { key, value }, 5000).catch(() => { droppedTotal++ })
    }, 180))
  }
  const storage = {
    getItem(k) { return mem[String(k)] ?? null },
    setItem(k, v) {
      k = String(k)
      v = String(v)
      if (mem[k] === v) return
      mem[k] = v
      persistKey(k, v)
    },
    removeItem(k) {
      k = String(k)
      if (!(k in mem)) return
      delete mem[k]
      persistKey(k, null)
    },
    clear() { for (const k of Object.keys(mem)) storage.removeItem(k) },
    key(i) { return Object.keys(mem)[i] ?? null },
    get length() { return Object.keys(mem).length },
  }
  for (const key of ['localStorage', 'sessionStorage']) {
    try { Object.defineProperty(W, key, { configurable: true, get: () => storage }) } catch { /* host-owned */ }
  }
  function hydrate(values) {
    if (!values || typeof values !== 'object') return
    for (const k of Object.keys(values)) {
      if (isWhitelisted(k) && values[k] != null && !(k in mem)) mem[k] = String(values[k])
    }
  }
  async function ready() {
    if (!host) throw missing()
    try {
      const result = await bridgeSend('uiState.get', {}, 1200)
      hydrate(result?.values || result)
    } catch { /* missing saved preferences do not prevent opening the page */ }
    // Keep startup independent of the import and never pass report contents to the UI.
    const migrationIssue = bridgeSend('migration', { force: false }, 45000).then(r => {
      if (r?.report?.ok === false || r?.report?.inProgress === true) return 'report'
      if (!r || r.ok === false) return 'check'
      hydrate(r.values)
    }, err => err.code === -32001 && err.data?.migrationReport === true ? 'report' : 'check')
    return { migrationIssue }
  }

  // -------------------------------------------------------------- icons
  const icons = new Map(), iconInflight = new Map()
  let iconChars = 0
  function iconPlaceholder(name, mask) {
    name = String(name || 'generic')
    let h = 0
    for (let i = 0; i < name.length; i++) h = (h * 31 + name.charCodeAt(i)) >>> 0
    const letter = (name.replace(/\.(svg|png)$/i, '').replace(/(^-|-$)/g, '') || '?').charAt(0).toUpperCase().replace(/[<&]/g, '?')
    const rect = mask ? '' : '<rect width="24" height="24" rx="6" fill="hsl(' + h % 360 + ',45%,46%)"/>'
    const svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">' + rect +
      '<text x="12" y="17.5" text-anchor="middle" font-family="sans-serif" font-size="16" font-weight="700" fill="' +
      (mask ? '#000' : '#fff') + '">' + letter + '</text></svg>'
    return 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg)
  }
  function iconUrl(name, mask) {
    name = String(name || 'generic')
    const key = mask ? name + '|m' : name
    if (icons.has(key)) {
      const url = icons.get(key)
      icons.delete(key)
      icons.set(key, url)
      return Promise.resolve(url)
    }
    if (iconInflight.has(key)) return iconInflight.get(key)
    const flight = bridgeSend('icon', mask ? { name, mask: true } : { name })
      .then(res => {
        const url = typeof res === 'string' ? res : res && (res.url || res.dataUrl || res.icon)
        if (typeof url !== 'string' || !/^(data|blob):/i.test(url)) throw new Error('icon: unsupported url')
        icons.set(key, url)
        iconChars += url.length
        while (icons.size > 160 || iconChars > 2 * 1024 * 1024) {
          const oldest = icons.keys().next().value
          iconChars -= icons.get(oldest).length
          icons.delete(oldest)
        }
        return url
      }).finally(() => iconInflight.delete(key))
    iconInflight.set(key, flight)
    return flight
  }
  function openExternal(url, mode) {
    url = String(url || '')
    if (!url || /^(javascript|data|file):/i.test(url)) return Promise.resolve({ opened: false, copied: false })
    const params = { url, mode: mode === 'copy' ? 'copy' : 'open' }
    return rpc('kettu.openExternal', params, { timeout: 15000 }).catch(() => bridgeSend('openExternal', params))
  }
  // A sandboxed Kettu page has no clipboard permission; the plugin host
  // writes the real system clipboard. Copy accepts any text, schemes and all.
  function copyText(text) {
    const url = String(text == null ? '' : text)
    if (!url) return Promise.resolve(false)
    const params = { url, mode: 'copy' }
    return rpc('kettu.openExternal', params, { timeout: 15000 })
      .catch(() => bridgeSend('openExternal', params))
      .then(res => !!(res && res.copied !== false))
      .catch(() => false)
  }

  // -------------------------------------------------------------------- HTTP
  function makeResponse(status, headers, bodyText, statusText = '') {
    const hmap = Object.create(null)
    if (headers && typeof headers === 'object') {
      for (const k of Object.keys(headers)) hmap[k.toLowerCase()] = String(headers[k])
    }
    const text = bodyText == null ? '' : String(bodyText)
    let jsonPromise
    return {
      ok: status >= 200 && status < 300, status, statusText,
      headers: {
        get(k) { return hmap[String(k).toLowerCase()] ?? null },
        has(k) { return String(k).toLowerCase() in hmap },
        forEach(fn) { for (const k of Object.keys(hmap)) fn(hmap[k], k) },
      },
      text() { return Promise.resolve(text) },
      json() { return jsonPromise ||= Promise.resolve().then(() => text ? JSON.parse(text) : null) },
      arrayBuffer() { return Promise.resolve(new TextEncoder().encode(text).buffer) },
    }
  }
  function parseUrl(input) {
    let raw = String(input?.url ?? input ?? '').trim().split('#', 1)[0]
    if (/^[a-zA-Z][a-zA-Z0-9+.-]*:|^\/\//.test(raw)) {
      const origin = W.location?.origin
      if (!origin || origin === 'null' || !/^https?:/i.test(raw) || !raw.startsWith(origin + '/')) return null
      raw = raw.slice(origin.length)
    }
    const at = raw.indexOf('?')
    const path = ('/' + (at < 0 ? raw : raw.slice(0, at)).replace(/^\.\//, '')).replace(/\/{2,}/g, '/')
    const query = Object.create(null)
    if (at >= 0) for (const pair of raw.slice(at + 1).split('&')) {
      if (!pair) continue
      const eq = pair.indexOf('=')
      let k = eq < 0 ? pair : pair.slice(0, eq)
      let v = eq < 0 ? '' : pair.slice(eq + 1)
      try {
        k = decodeURIComponent(k.replace(/\+/g, ' '))
        v = decodeURIComponent(v.replace(/\+/g, ' '))
      } catch { /* keep raw */ }
      if (!(k in query)) query[k] = v
      else if (Array.isArray(query[k])) query[k].push(v)
      else query[k] = [query[k], v]
    }
    return { path, query }
  }
  function headersToObject(h) {
    if (!h) return
    const out = {}
    if (typeof h.forEach === 'function' && !Array.isArray(h)) h.forEach((v, k) => { out[k] = String(v) })
    else for (const [k, v] of Array.isArray(h) ? h : Object.entries(h)) out[k] = String(v)
    return out
  }
  async function reassembleChunks(meta, signal) {
    const { transfer, chunks, bytes: expected } = meta
    // Tier 2 normally maps 1..N; retry 0..N-1 for older hosts.
    async function fetchFrom(base) {
      let cursor = 0
      const parts = new Array(chunks)
      async function worker() {
        while (cursor < chunks) {
          if (signal?.aborted) throw abortError()
          const idx = cursor++, seq = base + idx
          const res = await rpc('http.chunk', { transfer, seq }, { timeout: HTTP_TIMEOUT, signal })
          const data = typeof res === 'string' ? res : res?.data ?? res?.body ?? res?.chunk
          if (typeof data !== 'string') throw new Error('http.chunk returned no data for seq ' + seq)
          parts[idx] = data
        }
      }
      try { await Promise.all(Array.from({ length: Math.min(4, chunks) }, worker)) }
      finally { cursor = chunks }
      return parts.join('')
    }
    const body = await fetchFrom(1).catch(e => {
      if (signal?.aborted) throw e
      return fetchFrom(0)
    })
    if (expected) {
      const n = bytes(body)
      if (n !== expected) throw new Error('chunk bytes mismatch: expected ' + expected + ', got ' + n)
    }
    return body
  }
  async function request(params, { signal, timeout }) {
    if (signal?.aborted) throw abortError()
    const limit = params.path === '/api/plugins/choose' ? 320000 : HTTP_TIMEOUT
    const res = await rpc('http.request', params, { timeout: timeout || limit, signal })
    if (typeof res === 'string') return { status: 200, headers: {}, body: res }
    const body = res?.chunked ? await reassembleChunks(res, signal) : res?.body ?? res?.data ?? ''
    return { status: typeof res?.status === 'number' ? res.status : 200, ...(res?.statusText && { statusText: res.statusText }), headers: res?.headers || {}, body: typeof body === 'string' ? body : JSON.stringify(body) }
  }
  function httpRequest(req, opts = {}) {
    const method = String(opts.method || 'GET').toUpperCase()
    const params = { method, path: req.path }
    if (req.query && Object.keys(req.query).length) params.query = req.query
    if (opts.body != null) params.body = String(opts.body)
    if (opts.headers && Object.keys(opts.headers).length) params.headers = opts.headers
    // Share only the in-flight wire bytes. Each consumer gets its own response
    // and JSON object. A save, event, force refresh or abort needs a fresh read.
    if (method !== 'GET') reads.clear()
    if (method !== 'GET' || opts.signal || opts.timeout || params.body != null || params.query?.asked || params.query?.wait ||
        !/^\/api\/(?:state|providers|settings|groups|plugins|usage|update|upstream|caller-keys)$/.test(req.path)) return request(params, opts)
    const key = JSON.stringify(params)
    if (reads.has(key)) return reads.get(key)
    const flight = request(params, opts).finally(() => { if (reads.get(key) === flight) reads.delete(key) })
    reads.set(key, flight)
    return flight
  }
  async function fetchShim(input, init = {}) {
    const req = parseUrl(input)
    if (!req) throw new TypeError('Kettu page: network access to external URLs is disabled')
    const method = String(init.method || 'GET').toUpperCase()
    if (req.path === '/api/page-away') return makeResponse(204, {}, '')
    if (method === 'POST' && (req.path === '/api/copy' || req.path === '/api/open')) {
      let body
      try { body = JSON.parse(init.body || '{}') } catch { /* invalid action */ }
      if (req.path === '/api/open') {
        await openExternal(body?.url, 'open')
        return makeResponse(200, { 'content-type': 'application/json' }, 'null')
      }
      // Same answers as the gateway's /api/copy: 204 when the clipboard took
      // it, 501 otherwise, so the upstream copy() fallback can say so.
      if (typeof body?.text !== 'string' || !body.text) return makeResponse(400, { 'content-type': 'application/json' }, JSON.stringify({ error: 'text is required' }))
      const ok = await copyText(body.text)
      return ok ? makeResponse(204, {}, '') : makeResponse(501, {}, '')
    }
    try {
      const r = await httpRequest(req, { method, body: init.body, headers: headersToObject(init.headers), signal: init.signal })
      return makeResponse(r.status, r.headers, r.body, r.statusText)
    } catch (e) {
      if (e.name === 'AbortError') throw e
      // Transport failures go through the upstream UI's HTTP error handling.
      return makeResponse(502, { 'content-type': 'text/plain' }, e.message || 'Request failed')
    }
  }

  // Tier 3 native helpers (0.3.0): the console's own page calls these; they
  // reach the Go bridge through Tier 2's rpc envelope, same as window.kettu
  // messages, and never go through the sandboxed browser APIs the page lacks
  // (no <a download>, no Page Clipboard, no folder picker, no file input).
  // A native dialog can stay open for minutes, so its timeout is longer.
  // Every helper answers a plain result or rejects; callers fall back to the
  // gateway route / typed path only when dialogs are unavailable.
  function nativeCall(method, params, timeout) {
    return rpc('kettu.' + method, params || {}, { timeout: timeout || 90000 })
  }
  // Native dialog helpers answer:
  //   string  — the picked path (or the picked folder)
  //   ''      — the user cancelled the dialog
  //   null    — the native dialog is unavailable (method not found, or the
  //             host cannot show one), so callers fall back to the gateway
  //             route / typed path they used before 0.3.0.
  function dialogCall(method, params) {
    return nativeCall(method, params, 320000).then(
      (r) => {
        if (r?.canceled) return ''
        if (typeof r?.path !== 'string') throw new Error('Invalid dialog response')
        return r.path
      },
      (e) => {
        if (e?.code === -32601 || e?.data?.unavailable) return null
        throw e
      },
    )
  }
  function nativeFolder(defaultPath) {
    return dialogCall('chooseFolder', { title: 'Choose a folder', defaultPath: defaultPath || '' })
  }
  function nativeSavePath(defaultName, title, defaultDir) {
    return dialogCall('saveDialog', { title: title || 'Save file', defaultName: defaultName || '', defaultDir: defaultDir || '' })
  }
  function nativeOpenFile(title, defaultDir) {
    return dialogCall('openDialog', { title: title || 'Open file', defaultDir: defaultDir || '' })
  }
  function nativeSaveFile(path, data, overwrite) {
    const p = { path: path, overwrite: !!overwrite }
    if (data && data.base64 !== undefined) p.base64 = String(data.base64)
    else p.text = data == null ? '' : String(data.text != null ? data.text : data)
    return nativeCall('saveFile', p, 60000)
  }
  function nativeReadFile(path, as) {
    return nativeCall('readFile', { path: path, as: as || '' }, 30000)
  }
  function nativeReveal(path) {
    return nativeCall('openPath', { path: path, mode: 'reveal' }, 15000)
  }
  function nativeLan() {
    return nativeCall('lan', {}, 8000)
  }
  function nativeCapabilities() {
    return nativeCall('capabilities', {}, 5000).catch(() => null)
  }
  // User-facing notices: the page's own status line when it exists (it runs
  // inside the app scope), else a short transient element in the corner.
  function notify(text, tone) {
    text = String(text == null ? '' : text)
    if (!text) return
    try {
      const box = D.createElement('div')
      box.className = 'kg-native-toast' + (tone ? ' ' + tone : '')
      box.setAttribute('role', 'status')
      box.textContent = text
      D.body.appendChild(box)
      timers.setTimeout(() => box.remove(), 3200)
    } catch { /* ignore */ }
  }

  async function nativeSaveExport(route, query, defaultName, title) {
    try {
      const out = await nativeCall('saveExport', { route, query, defaultName, title }, 385000)
      if (!out?.ok && !out?.canceled) throw new Error('Export failed')
      return out
    } catch (e) {
      if (e.code === -32601 || e.data?.unavailable) return null
      throw e
    }
  }

  W.open = function (url) {
    openExternal(url, 'open').catch(() => {})
    return null
  }
  W.fetch = fetchShim
  // Kettu stops a plugin page on any URL change. Nav state lives in uiState.
  if (W.history) {
    W.history.replaceState = function (state, title) {
      return undefined
    }
    W.history.pushState = function (state, title) {
      return undefined
    }
  }
  W.bootPrefs ||= {}
  W.bootPrefs.web = true
  W.bootPrefs.version ||= '0.1.7638'
  W.bootPrefs.pluginConfig ||= {}
  W.bootPrefs.featuresOff ||= []
  W.bootPrefs.useForHidden ||= []
  if (typeof host?.postMessage !== 'function' || typeof host.onMessage !== 'function') host = null
  if (host) {
    try { host.onMessage(onHostMessage) } catch { host = null }
  }
  if (host) {
    if (host.locale) applyLocale(host.locale)
    applyTheme(host.theme)
    try { host.onTheme?.(applyTheme) } catch { /* optional */ }
    try { host.onLocale?.(applyLocale) } catch { /* optional */ }
  }
  W.__kgBridge = {
    ready, whenVisible, timers, checkListener, rpc, bridge: bridgeSend, fetch: fetchShim, httpRequest, openExternal, iconUrl,
    iconUrlSync: name => icons.get(name) || iconPlaceholder(name, false),
    iconMaskSync: name => icons.get(name + '|m') || iconPlaceholder(name, true),
    iconPlaceholder,
    uiStateGet: key => bridgeSend('uiState.get', key ? { key } : {}),
    uiStateSet: (key, value) => bridgeSend('uiState.set', { key, value }),
    exportInfo: protocol => rpc('kettu.exportInfo', { protocol: protocol || 'anthropic' }, { timeout: 15000 }),
    loopbackKey: () => bridgeSend('loopbackKey', {}, 5000),
    migration: (force = false) => bridgeSend('migration', { force: force === true }, 45000),
    nativeCall, nativeFolder, nativeSavePath, nativeOpenFile, nativeSaveFile, nativeReadFile, nativeReveal, nativeLan, nativeCapabilities, notify,
    nativeSaveExport,
    storage, isWhitelisted, emitEvent: handleHostEvent,
    stats: () => ({ sent: sent.map(s => s.at), sentTotal, queued: queue.length, dropped: droppedTotal }),
    __onHostMessage: onHostMessage, RATE_MAX_PER_WINDOW, CHUNK_LIMIT,
  }
})()

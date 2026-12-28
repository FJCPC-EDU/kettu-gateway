// Kettu bridge runtime tests against the source (ui/runtime/bridge.js):
// message envelopes, the 50 msg/s cap, chunked HTTP, uiState whitelist,
// icons, external links, host events, theme, locale and Trusted Types.
// Runs in a plain vm "window" with a fake Kettu host, no DOM needed.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import vm from 'node:vm'
import { fileURLToPath } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const bridgeSrc = fs.readFileSync(path.resolve(here, '../../ui/runtime/bridge.js'), 'utf8')
const wait = (ms) => new Promise((r) => setTimeout(r, ms))
const plain = (v) => JSON.parse(JSON.stringify(v))

function makeEnv(opts = {}) {
  const docListeners = new Map()
  const rootProps = {}
  const document = {
    hidden: false,
    documentElement: {
      dataset: {},
      style: {
        colorScheme: '',
        setProperty(k, v) {
          rootProps[k] = v
        },
      },
    },
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, [])
      docListeners.get(type).push(fn)
    },
  }
  const historyCalls = { replaceState: 0, pushState: 0 }
  const sandbox = {
    console: opts.console || console,
    Date,
    setTimeout,
    clearTimeout,
    setInterval,
    clearInterval,
    TextEncoder,
    document,
    location: { origin: 'http://localhost', href: 'http://localhost/', search: '' },
    navigator: opts.navigator || {},
    history: {
      replaceState() {
        historyCalls.replaceState++
      },
      pushState() {
        historyCalls.pushState++
      },
    },
    trustedTypes: opts.trustedTypes,
    __KG_GOLDEN: opts.golden,
  }
  sandbox.window = sandbox
  sandbox.globalThis = sandbox
  sandbox.self = sandbox
  if (opts.host) sandbox.kettu = opts.host
  vm.createContext(sandbox)
  vm.runInContext(bridgeSrc, sandbox, { filename: 'bridge.js' })
  return {
    w: sandbox,
    document,
    rootProps,
    bridge: sandbox.__kgBridge,
    historyCalls,
    dispatchDoc(type) {
      for (const fn of docListeners.get(type) || []) fn({ type })
    },
  }
}

// A fake Tier 2 host: replies arrive as microtasks, like a real round trip.
function fakeHost(handler, extra = {}) {
  let onMessageCb = null
  const host = {
    locale: 'zh-CN',
    theme: null,
    received: [],
    ...extra,
    postMessage(msg) {
      host.received.push(msg)
      Promise.resolve().then(() => handler(msg, host))
    },
    onMessage(cb) {
      onMessageCb = cb
    },
    onLocale(cb) {
      host.setLocale = cb
    },
    onTheme(cb) {
      host.setTheme = cb
    },
    reply(env, result) {
      onMessageCb({ type: env.type + '.result', reqId: env.reqId, ok: true, result })
    },
    replyError(env, message) {
      onMessageCb({ type: env.type + '.result', reqId: env.reqId, ok: false, error: { code: -32000, message } })
    },
  }
  return host
}

test('history.replaceState/pushState are pure no-ops: real methods never run', () => {
  const env = makeEnv()
  const h = env.w.history
  assert.equal(typeof h.replaceState, 'function')
  assert.equal(typeof h.pushState, 'function')
  // Native signature (data, unused, optional url): arity and return preserved.
  assert.equal(h.replaceState.length, 2)
  assert.equal(h.pushState.length, 2)
  assert.equal(h.replaceState({ view: 'groups' }, '', '?view=groups'), undefined)
  assert.equal(h.pushState({ view: 'usage' }, '', '?view=usage'), undefined)
  assert.equal(h.replaceState(null, '', 'https://evil.example/'), undefined)
  assert.equal(env.historyCalls.replaceState, 0, 'real history.replaceState must never be called')
  assert.equal(env.historyCalls.pushState, 0, 'real history.pushState must never be called')
  // Calling them without arguments still succeeds (upstream syncURL paths).
  assert.equal(h.replaceState(), undefined)
  assert.equal(h.pushState(), undefined)
  assert.equal(env.historyCalls.replaceState, 0)
  assert.equal(env.historyCalls.pushState, 0)
})

test('http.request envelope, same-origin URLs and external URL refusal', async () => {
  const requests = []
  const host = fakeHost((msg, h) => {
    if (msg.method === 'http.request') {
      requests.push(msg)
      h.reply(msg, { status: 201, headers: { 'content-type': 'application/json', 'x-test': 'yes' }, body: '{"ok":true}' })
      return
    }
    h.reply(msg, {})
  })
  const env = makeEnv({ host })
  const res = await env.bridge.fetch('/api/echo?q=1&q=2', {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: '{"a":1}',
  })
  assert.equal(res.status, 201)
  assert.equal(res.headers.get('x-test'), 'yes')
  assert.equal(res.headers.has('x-test'), true)
  assert.deepEqual(plain(await res.json()), { ok: true })
  assert.equal(requests.length, 1)
  assert.equal(requests[0].type, 'rpc')
  assert.match(requests[0].reqId, /^kg-/)
  assert.equal(requests[0].method, 'http.request')
  assert.deepEqual(plain(requests[0].params), {
    method: 'POST',
    path: '/api/echo',
    query: { q: ['1', '2'] },
    body: '{"a":1}',
    headers: { 'content-type': 'application/json' },
  })

  // An absolute URL on the page's own origin is reduced to its path.
  const res2 = await env.bridge.fetch('http://localhost/api/echo?x=1')
  assert.equal(res2.status, 201)
  assert.deepEqual(plain(requests[1].params), { method: 'GET', path: '/api/echo', query: { x: '1' } })

  // The page has no network of its own.
  await assert.rejects(env.bridge.fetch('https://example.com/api'), /network access to external URLs is disabled/)
  await assert.rejects(env.bridge.fetch('ftp://example.com/x'), /network access to external URLs is disabled/)
  assert.equal(requests.length, 2)
})

test('rate limiter caps at <=50 messages/s with no drops or reordering', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'] })
  const arrivals = []
  const seen = []
  const host = fakeHost((msg, h) => {
    seen.push(msg.reqId)
    h.reply(msg, { values: {} })
  })
  // Measure the host boundary, not the reply microtask, which can run much later.
  const post = host.postMessage
  host.postMessage = msg => {
    arrivals.push({ at: Date.now(), method: msg.method, type: msg.type, reqId: msg.reqId })
    post(msg)
  }
  const env = makeEnv({ host })
  const b = env.bridge
  assert.ok(b.RATE_MAX_PER_WINDOW <= 50, 'window cap must sit at or below Kettu 50/s')
  const total = 112
  const send = i => b.bridge('uiState.get', { i })
  const requests = Array.from({ length: 12 }, (_, i) => send(i))
  // A busy turn can spread out the sends without running the fake host's
  // microtasks. Those replies must not be counted as arrivals at the boundary.
  t.mock.timers.tick(25)
  for (let i = requests.length; i < total; i++) requests.push(send(i))
  await Promise.resolve()
  t.mock.timers.tick(979)
  await Promise.resolve()
  t.mock.timers.tick(25)
  await Promise.resolve()
  t.mock.timers.tick(1004)
  const out = await Promise.all(requests)
  assert.equal(out.length, total)
  assert.equal(host.received.length, total)
  assert.equal(b.stats().dropped, 0)
  assert.equal(b.stats().queued, 0)
  assert.equal(b.stats().sentTotal, total)
  // Every envelope keeps its concrete shape and unique reqId.
  for (const msg of host.received) {
    assert.equal(msg.type, 'bridge')
    assert.match(msg.reqId, /^kgb-/)
    assert.equal(msg.method, 'uiState.get')
    assert.equal(typeof msg.params.i, 'number')
  }
  assert.equal(new Set(seen).size, total)
  assert.deepEqual(host.received.map(msg => msg.params.i), Array.from({ length: total }, (_, i) => i))
  // Sliding 1s window: at most 50 arrivals, whatever the scheduler did.
  let maxInWindow = 0
  for (let i = 0; i < arrivals.length; i++) {
    let n = 0
    for (let j = i; j < arrivals.length && arrivals[j].at - arrivals[i].at < 1000; j++) n++
    if (n > maxInWindow) maxInWindow = n
  }
  assert.ok(maxInWindow <= 50, `window saw ${maxInWindow} messages in 1s`)
  assert.ok(maxInWindow <= b.RATE_MAX_PER_WINDOW, `window should stay at ${b.RATE_MAX_PER_WINDOW}, saw ${maxInWindow}`)
  // 112 messages cannot all fit in the first second: the queue really waited.
  assert.ok(arrivals[arrivals.length - 1].at - arrivals[0].at >= 1500, 'burst must be throttled across windows')
})

test('a truncated listing is not delivered as a successful response', async () => {
  const host = fakeHost((msg, h) => {
    if (msg.method === 'http.request') h.reply(msg, { chunked: true, transfer: 'short', bytes: 30, chunks: 1 })
    else if (msg.method === 'http.chunk') h.reply(msg, { data: '{"listings":[]}' })
    else h.reply(msg, {})
  })
  const env = makeEnv({ host })
  await assert.rejects(env.bridge.httpRequest({ path: '/api/plugins/market' }), /chunk bytes mismatch/)
})

test('chunked HTTP responses (>700KB) reassemble via http.chunk, 1-based and 0-based', async () => {
  const body = JSON.stringify({ data: 'x'.repeat(800 * 1024) })
  const bytes = Buffer.byteLength(body)
  const CHUNK = 250 * 1000
  const pieces = []
  for (let i = 0; i < body.length; i += CHUNK) pieces.push(body.slice(i, i + CHUNK))

  // 1-based seq: 1..N
  {
    const rpcCalls = []
    const host = fakeHost((msg, h) => {
      rpcCalls.push(plain(msg))
      if (msg.method === 'http.request') {
        h.reply(msg, { status: 200, headers: { 'content-type': 'application/json' }, chunked: true, transfer: 'T-1', bytes, chunks: pieces.length })
      } else if (msg.method === 'http.chunk') {
        const s = msg.params.seq
        if (msg.params.transfer === 'T-1' && s >= 1 && s <= pieces.length) h.reply(msg, { data: pieces[s - 1] })
        else h.replyError(msg, 'bad seq ' + s)
      } else h.reply(msg, {})
    })
    const env = makeEnv({ host })
    assert.equal(env.bridge.CHUNK_LIMIT, 700 * 1024)
    assert.ok(bytes > env.bridge.CHUNK_LIMIT, 'fixture must exceed the 700KB chunk threshold')
    const res = await env.bridge.httpRequest({ path: '/api/big', query: {} }, { method: 'GET' })
    assert.equal(res.status, 200)
    assert.equal(res.headers['content-type'], 'application/json')
    assert.equal(res.body, body)
    const reqCall = rpcCalls.find((c) => c.method === 'http.request')
    assert.deepEqual(reqCall.params, { method: 'GET', path: '/api/big' })
    const seqs = rpcCalls.filter((c) => c.method === 'http.chunk').map((c) => c.params.seq).sort((a, b) => a - b)
    assert.deepEqual(seqs, [1, 2, 3, 4])
    assert.ok(rpcCalls.every((c) => c.method !== 'http.chunk' || c.params.transfer === 'T-1'))
  }

  // 0-based seq: 0..N-1 — the first attempt (1..N) fails and is retried from 0.
  {
    const chunkSeqs = []
    const host = fakeHost((msg, h) => {
      if (msg.method === 'http.request') {
        h.reply(msg, { status: 200, headers: {}, chunked: true, transfer: 'T-0', bytes, chunks: pieces.length })
      } else if (msg.method === 'http.chunk') {
        const s = msg.params.seq
        chunkSeqs.push(s)
        if (s >= 0 && s < pieces.length) h.reply(msg, { data: pieces[s] })
        else h.replyError(msg, new Error('chunk ' + s + ' not found'))
      } else h.reply(msg, {})
    })
    const env = makeEnv({ host })
    const res = await env.bridge.httpRequest({ path: '/api/big0' }, { method: 'GET' })
    assert.equal(res.body, body)
    assert.ok(chunkSeqs.includes(4), 'first (1-based) attempt asks for seq 4')
    assert.ok(chunkSeqs.includes(0), 'fallback retries from seq 0')
    for (let s = 0; s < pieces.length; s++) assert.ok(chunkSeqs.includes(s), 'seq ' + s + ' requested')
  }

  // A small response takes the plain path, no http.chunk at all.
  {
    const host = fakeHost((msg, h) => {
      if (msg.method === 'http.request') h.reply(msg, { status: 200, headers: {}, body: 'tiny' })
      else if (msg.method === 'http.chunk') h.replyError(msg, 'must not be called')
      else h.reply(msg, {})
    })
    const env = makeEnv({ host })
    const res = await env.bridge.httpRequest({ path: '/api/small' })
    assert.equal(res.body, 'tiny')
    assert.equal(host.received.filter((m) => m.method === 'http.chunk').length, 0)
  }
})

test('uiState hydrates whitelisted keys, persists debounced changes only', async () => {
  const sets = []
  const host = fakeHost((msg, h) => {
    if (msg.type === 'bridge' && msg.method === 'uiState.get' && !msg.params.key) {
      h.reply(msg, { values: { 'magpie.lastView': 'groups', 'magpie.pluginTab': 'builtin', 'magpie.secretToken': 'leak', hack: 'x' } })
      return
    }
    if (msg.type === 'bridge' && msg.method === 'uiState.get') {
      h.reply(msg, { value: 'groups' })
      return
    }
    if (msg.method === 'migration') {
      h.reply(msg, { values: { 'magpie.nav': '1', 'magpie.lastView': 'routing', 'magpie.apiKey': 'nope' } })
      return
    }
    if (msg.method === 'uiState.set') {
      sets.push(plain(msg.params))
      h.reply(msg, { saved: true })
      return
    }
    h.reply(msg, {})
  })
  const env = makeEnv({ host })
  const b = env.bridge
  assert.ok(!('mock' in b) && !('isMock' in b))
  await b.ready()
  await wait(30) // migration is a best-effort background call after hydration
  assert.equal(env.w.localStorage.getItem('magpie.lastView'), 'groups', 'hydrated value wins over migration')
  assert.equal(env.w.localStorage.getItem('magpie.pluginTab'), 'builtin')
  assert.equal(env.w.localStorage.getItem('magpie.nav'), '1')
  assert.equal(env.w.localStorage.getItem('magpie.secretToken'), null)
  assert.equal(env.w.localStorage.getItem('hack'), null)
  assert.equal(env.w.localStorage.getItem('magpie.apiKey'), null)

  const order = []
  order.push(host.received.findIndex((m) => m.method === 'uiState.get'))
  order.push(host.received.findIndex((m) => m.method === 'migration'))
  assert.ok(order[0] >= 0 && order[1] > order[0], 'migration runs after uiState.get')
  assert.equal(host.received[order[1]].params.force, false)

  // Whitelist rules
  for (const key of ['magpie.lastView', 'magpie.pluginTab', 'magpie.usageEvery', 'magpie.maskSeen', 'magpie.gwScroll', 'magpie.sort.x']) {
    assert.equal(b.isWhitelisted(key), true, key)
  }
  for (const key of ['magpie.secretToken', 'magpie.apiKey', 'magpie.password', 'magpie.usageSecret', 'other', '', 'x'.repeat(121)]) {
    assert.equal(b.isWhitelisted(key), false, key)
  }

  env.w.localStorage.setItem('magpie.lastView', 'routing')
  env.w.localStorage.setItem('magpie.pluginTab', 'discover')
  env.w.localStorage.setItem('magpie.pluginTab', 'installed') // debounced: one set, latest value
  env.w.localStorage.setItem('magpie.secretToken', 'leak')
  env.w.localStorage.setItem('some.other', 'x')
  env.w.localStorage.setItem('magpie.usageNote', 'y'.repeat(9000)) // too large
  env.w.localStorage.removeItem('magpie.nav')
  await wait(450)
  const byKey = Object.fromEntries(sets.map((s) => [s.key, s.value]))
  assert.deepEqual(Object.keys(byKey).sort(), ['magpie.lastView', 'magpie.nav', 'magpie.pluginTab'])
  assert.equal(byKey['magpie.lastView'], 'routing')
  assert.equal(byKey['magpie.pluginTab'], 'installed')
  assert.equal(byKey['magpie.nav'], null)
  assert.equal(sets.length, 3)

  // Direct bridge helpers keep the v1 envelope shape.
  await b.uiStateGet('magpie.lastView')
  await b.uiStateSet('magpie.lastView', 'providers')
  const gets = host.received.filter((m) => m.method === 'uiState.get' && m.params.key === 'magpie.lastView')
  assert.equal(gets.length, 1)
  assert.equal(gets[0].type, 'bridge')
  const direct = host.received.filter((m) => m.method === 'uiState.set' && m.reqId.startsWith('kgb-')).at(-1)
  assert.deepEqual(plain(direct.params), { key: 'magpie.lastView', value: 'providers' })
})

test('icons come through bridge.icon as data:/blob: only, with mask hint', async () => {
  const maskUrl = 'data:image/svg+xml;charset=utf-8,%3Csvg%20id%3D%22mask%22%2F%3E'
  const colorUrl = 'data:image/svg+xml;charset=utf-8,%3Csvg%2F%3E'
  const host = fakeHost((msg, h) => {
    if (msg.method === 'icon') {
      if (msg.params.name === 'claude-color') h.reply(msg, msg.params.mask ? { url: maskUrl } : colorUrl)
      else if (msg.params.name === 'bad') h.reply(msg, { url: 'https://evil.example/x.png' })
      else if (msg.params.name === 'rawbad') h.reply(msg, 'https://evil.example/raw.png')
      else h.replyError(msg, 'unknown icon')
      return
    }
    h.reply(msg, {})
  })
  const env = makeEnv({ host })
  const b = env.bridge
  const before = b.iconUrlSync('claude-color')
  const maskBefore = b.iconMaskSync('claude-color')
  assert.match(before, /^data:image\/svg\+xml/)
  assert.match(before, /%3Crect|%3Csvg/)
  assert.ok(decodeURIComponent(before).includes('<rect'), 'color placeholder is a tinted tile')
  assert.ok(!decodeURIComponent(maskBefore).includes('<rect'), 'mask placeholder must not paint an opaque tile')
  assert.ok(decodeURIComponent(maskBefore).includes('#000'))
  assert.notEqual(before, maskBefore)

  const color = await b.iconUrl('claude-color')
  assert.equal(color, colorUrl)
  assert.equal(b.iconUrlSync('claude-color'), colorUrl)
  const mask = await b.iconUrl('claude-color', true)
  assert.equal(mask, maskUrl)
  assert.equal(b.iconMaskSync('claude-color'), maskUrl)
  const iconCalls = host.received.filter((m) => m.method === 'icon')
  assert.equal(iconCalls.length, 2)
  assert.deepEqual(plain(iconCalls[0].params), { name: 'claude-color' })
  assert.deepEqual(plain(iconCalls[1].params), { name: 'claude-color', mask: true })
  assert.equal(iconCalls[0].type, 'bridge')

  // Cached: no second round trip.
  await b.iconUrl('claude-color')
  await b.iconUrl('claude-color', true)
  assert.equal(host.received.filter((m) => m.method === 'icon').length, 2)

  await assert.rejects(b.iconUrl('bad'), /unsupported url/)
  await assert.rejects(b.iconUrl('rawbad'), /unsupported url/)
  assert.ok(b.iconUrlSync('bad').startsWith('data:image/svg+xml'), 'failed icons fall back to the placeholder')
})

test('external links use kettu.openExternal (window.open neutralised, api/open bridged)', async () => {
  const host = fakeHost((msg, h) => {
    if (msg.method === 'kettu.openExternal') {
      if (String(msg.params.url).includes('fallback')) {
        h.replyError(msg, 'not supported')
        return
      }
      h.reply(msg, { opened: true })
      return
    }
    if (msg.type === 'bridge' && msg.method === 'openExternal') {
      h.reply(msg, { opened: true })
      return
    }
    h.reply(msg, {})
  })
  let copied = null
  const env = makeEnv({
    host,
    navigator: { clipboard: { writeText: async (text) => { copied = text } } },
  })
  const b = env.bridge
  const opened = await b.openExternal('https://example.com/doc', 'open')
  assert.deepEqual(plain(opened), { opened: true })
  const first = host.received.find((m) => m.method === 'kettu.openExternal')
  assert.equal(first.type, 'rpc')
  assert.deepEqual(plain(first.params), { url: 'https://example.com/doc', mode: 'open' })

  // window.open never navigates: it goes to the bridge and returns null.
  assert.equal(env.w.open('https://example.com/win'), null)
  await wait(20)
  assert.ok(host.received.some((m) => m.method === 'kettu.openExternal' && m.params.url === 'https://example.com/win'))

  // The API helper posts to /api/open, handled locally.
  const r = await env.bridge.fetch('/api/open', { method: 'POST', body: JSON.stringify({ url: 'https://example.com/from-api' }) })
  assert.equal(r.status, 200)
  await wait(10)
  assert.ok(host.received.some((m) => m.method === 'kettu.openExternal' && m.params.url === 'https://example.com/from-api'))

  // Dangerous schemes never reach the host.
  const n = host.received.length
  for (const bad of ['javascript:alert(1)', 'data:text/html,<b>x</b>', 'file:///etc/passwd']) {
    assert.deepEqual(plain(await b.openExternal(bad)), { opened: false, copied: false })
  }
  await wait(10)
  assert.equal(host.received.filter((m) => m.method === 'kettu.openExternal').length, host.received.slice(0, n).filter((m) => m.method === 'kettu.openExternal').length)

  // A host without kettu.openExternal falls back to bridge openExternal.
  const fb = await b.openExternal('https://example.com/fallback')
  assert.deepEqual(plain(fb), { opened: true })
  assert.ok(host.received.some((m) => m.type === 'bridge' && m.method === 'openExternal' && m.params.url === 'https://example.com/fallback'))

  // /api/copy goes through the plugin host's system clipboard (the sandboxed
  // Kettu page has no clipboard permission), answered like the gateway's
  // route: 204 when it took the text, 501 when it did not.
  const cr = await env.bridge.fetch('/api/copy', { method: 'POST', body: JSON.stringify({ text: 'hello' }) })
  assert.equal(cr.status, 204)
  const copyMsg = host.received.filter((m) => m.method === 'kettu.openExternal' && m.params.mode === 'copy').at(-1)
  assert.deepEqual(plain(copyMsg.params), { url: 'hello', mode: 'copy' })
  assert.equal(copied, null, 'page clipboard is never relied on')
  // Copy text is not a URL: dangerous schemes are copied as plain text.
  const jsCopy = await env.bridge.fetch('/api/copy', { method: 'POST', body: JSON.stringify({ text: 'javascript:alert(1)' }) })
  assert.equal(jsCopy.status, 204)
  assert.equal(host.received.filter((m) => m.method === 'kettu.openExternal' && m.params.mode === 'copy').at(-1).params.url, 'javascript:alert(1)')
  // Host refusal falls through as 501 so upstream copy() shows the text.
  const failHost = fakeHost((msg, h) => {
    if (msg.method === 'kettu.openExternal') { h.replyError(msg, 'no clipboard'); return }
    h.replyError(msg, 'no clipboard')
  })
  const envFail = makeEnv({ host: failHost })
  const failed = await envFail.bridge.fetch('/api/copy', { method: 'POST', body: JSON.stringify({ text: 'nope' }) })
  assert.equal(failed.status, 501)
  // Empty text is rejected, not silently reported as copied.
  const empty = await env.bridge.fetch('/api/copy', { method: 'POST', body: JSON.stringify({ text: '' }) })
  assert.equal(empty.status, 400)
})

test('host events: coalesced, <=10/s, deferred while document.hidden, flushed on visible', async () => {
  const host = fakeHost((msg, h) => h.reply(msg, {}))
  const env = makeEnv({ host })
  const calls = { state: [], usage: [], 'plugin.install': [] }
  env.w.__kgAppEvents = {
    state: (d) => calls.state.push({ at: Date.now(), d }),
    usage: (d) => calls.usage.push({ at: Date.now(), d }),
    'plugin.install': (d) => calls['plugin.install'].push({ at: Date.now(), d }),
  }
  const b = env.bridge

  // A burst of the same type: the first is drawn at once, the rest coalesce
  // into one trailing call carrying the latest payload.
  b.emitEvent('state', { n: 1 })
  assert.equal(calls.state.length, 1)
  assert.deepEqual(plain(calls.state[0].d), { n: 1 })
  for (let i = 0; i < 30; i++) b.emitEvent('usage', { n: i })
  assert.equal(calls.usage.length, 1, 'first usage event draws immediately')
  await wait(160)
  assert.equal(calls.usage.length, 2, 'coalesced tail fires once')
  assert.deepEqual(plain(calls.usage[1].d), { n: 29 }, 'latest payload wins')
  await wait(120)
  assert.equal(calls.usage.length, 2, 'no extra tail')

  // Sustained stream: dispatches stay spaced ~100ms, at or under 10/s,
  // whatever the scheduler does with the arrival cadence.
  const startN = calls.state.length
  const startedAt = Date.now()
  for (let i = 0; i < 24; i++) {
    b.__onHostMessage({ type: 'event', event: 'gateway.state', data: { n: i } })
    await wait(15)
  }
  await wait(130)
  const elapsed = Date.now() - startedAt
  const stamps = calls.state.slice(startN).map((c) => c.at)
  assert.ok(stamps.length >= 2, `expected several dispatches over ${elapsed}ms, got ${stamps.length}`)
  assert.ok(stamps.length <= 24)
  let maxPerSecond = 0
  for (let i = 0; i < stamps.length; i++) {
    let n = 0
    for (let j = i; j < stamps.length && stamps[j] - stamps[i] < 1000; j++) n++
    if (n > maxPerSecond) maxPerSecond = n
  }
  assert.ok(maxPerSecond <= 10, `events must stay <=10/s, saw ${maxPerSecond}`)
  for (let i = 1; i < stamps.length; i++) assert.ok(stamps[i] - stamps[i - 1] >= 80, 'dispatches are spaced ~100ms')

  // Unknown events are ignored; aliases normalise.
  const beforeUnknown = calls.state.length + calls.usage.length + calls['plugin.install'].length
  b.emitEvent('nope', {})
  assert.equal(calls.state.length + calls.usage.length + calls['plugin.install'].length, beforeUnknown)

  // While the document is hidden: zero dispatches; pending values are kept.
  env.document.hidden = true
  env.dispatchDoc('visibilitychange')
  const beforeHidden = { state: calls.state.length, usage: calls.usage.length, install: calls['plugin.install'].length }
  b.emitEvent('state', { hidden: true })
  b.emitEvent('usage', { hidden: 'first' })
  b.emitEvent('usage', { hidden: 'last' })
  b.__onHostMessage({ type: 'event', event: 'plugin.install', data: { hidden: true } })
  await wait(260)
  assert.equal(calls.state.length, beforeHidden.state, 'state deferred while hidden')
  assert.equal(calls.usage.length, beforeHidden.usage, 'usage deferred while hidden')
  assert.equal(calls['plugin.install'].length, beforeHidden.install, 'plugin.install deferred while hidden')

  // Visible again: one dispatch per pending type, with the latest payload.
  env.document.hidden = false
  env.dispatchDoc('visibilitychange')
  assert.equal(calls.state.length, beforeHidden.state + 1)
  assert.deepEqual(plain(calls.state.at(-1).d), { hidden: true })
  assert.equal(calls.usage.length, beforeHidden.usage + 1)
  assert.deepEqual(plain(calls.usage.at(-1).d), { hidden: 'last' })
  assert.equal(calls['plugin.install'].length, beforeHidden.install + 1)
  await wait(150)
  assert.equal(calls.usage.length, beforeHidden.usage + 1, 'no duplicate flush')
  // A second visibilitychange with nothing pending does nothing.
  env.dispatchDoc('visibilitychange')
  assert.equal(calls.state.length, beforeHidden.state + 1)

  // Only the ported app uses the pausable clock, never the host or RPC deadlines.
  const ticks = []
  const clock = b.timers
  assert.equal(env.w.setInterval, setInterval)
  const id = clock.setInterval(() => ticks.push(1), 20)
  env.document.hidden = true
  env.dispatchDoc('visibilitychange')
  const one = clock.setTimeout(() => ticks.push(2), 20)
  const gone = clock.setInterval(() => ticks.push(3), 20)
  clock.clearInterval(gone)
  await wait(90)
  assert.equal(ticks.length, 0, 'interval and delayed work must not fire while hidden')
  env.document.hidden = false
  env.dispatchDoc('visibilitychange')
  await wait(90)
  clock.clearInterval(id)
  clock.clearTimeout(one)
  assert.ok(ticks.includes(1), 'interval resumes when visible')
  assert.deepEqual(ticks.filter(n => n !== 1), [2])
})

test('theme maps Kettu CSS variables to Magpie tokens; locale normalises', async () => {
  const theme = {
    mode: 'dark',
    tokens: {
      '--bg-app': '#101014',
      '--bg-surface': '#18181d',
      '--bg-elevated': '#22222a',
      '--text-primary': '#f4f4f5',
      '--text-secondary': '#c8c8d0',
      '--text-muted': '#8a8a96',
      '--border': '#2c2c36',
      '--primary-from': '#f97316',
      '--primary-soft': '#f9731626',
      '--success': '#22c55e',
      '--danger': '#ef4444',
      '--warning': '#f59e0b',
      '--border-subtle': '',
    },
  }
  const trustedTypes = {
    policies: [],
    createPolicy(name, spec) {
      this.policies.push([name, spec])
      return spec
    },
  }
  const host = fakeHost((msg, h) => h.reply(msg, {}), { theme, locale: 'zh-CN' })
  const env = makeEnv({ host, trustedTypes })
  const b = env.bridge
  assert.equal(env.w.bootPrefs.locale, 'zh-CN')
  assert.equal(env.document.documentElement.dataset.theme, 'dark')
  assert.equal(env.document.documentElement.style.colorScheme, 'dark')
  assert.equal(env.w.__kgThemeMode, 'dark')
  assert.equal(env.rootProps['--bg-app'], '#101014', 'original Kettu token is kept too')
  assert.equal(env.rootProps['--bg'], '#101014')
  assert.equal(env.rootProps['--card'], '#18181d')
  assert.equal(env.rootProps['--pill'], '#22222a')
  assert.equal(env.rootProps['--fg'], '#f4f4f5')
  assert.equal(env.rootProps['--fg-2'], '#c8c8d0')
  assert.equal(env.rootProps['--muted'], '#8a8a96')
  assert.equal(env.rootProps['--line'], '#2c2c36')
  assert.equal(env.rootProps['--accent'], '#f97316')
  assert.equal(env.rootProps['--green'], '#22c55e')
  assert.equal(env.rootProps['--red'], '#ef4444')
  assert.equal(env.rootProps['--amber'], '#f59e0b')
  assert.equal('--line-2' in env.rootProps, false, 'empty tokens are skipped')
  assert.equal(env.rootProps['--primary-soft'], '#f9731626')
  assert.equal(env.rootProps['--accent-soft'], '#f9731626')

  // Never replace the host's HTML checks or grant blanket script / URL trust.
  assert.equal(trustedTypes.policies.length, 0)
  assert.equal(env.w.trustedTypes, trustedTypes)

  // Live theme switch
  const themes = []
  env.w.__kgAppEvents = { theme: (t) => themes.push(t.mode) }
  host.setTheme({ mode: 'light', tokens: { '--bg-app': '#ffffff', '--primary-from': '#2563eb', '--text-primary': '#1c1c21' } })
  assert.equal(env.document.documentElement.dataset.theme, 'light')
  assert.equal(env.w.__kgThemeMode, 'light')
  assert.equal(env.rootProps['--bg'], '#ffffff')
  assert.equal(env.rootProps['--accent'], '#2563eb')
  assert.equal(env.rootProps['--fg'], '#1c1c21')
  assert.deepEqual(themes, ['light'])

  // Locale: zh-* -> zh, en-* / unknown -> en, callbacks keep raw locale.
  const seen = []
  env.w.__kgAppEvents = { locale: (l) => seen.push(l) }
  host.setLocale('zh-Hans')
  assert.equal(env.w.__kgLocale, 'zh')
  assert.equal(env.w.bootPrefs.locale, 'zh-Hans')
  assert.equal(env.document.documentElement.lang, undefined, 'bridge alone never writes documentElement.lang')
  host.setLocale('en-GB')
  assert.equal(env.w.__kgLocale, 'en')
  host.setLocale('fr-FR')
  assert.equal(env.w.__kgLocale, 'en')
  assert.deepEqual(seen, ['zh', 'en', 'en'])
})

test('missing or broken host fails closed even with a golden global', async () => {
  const golden = { uiState: { 'magpie.lastView': 'masking', 'magpie.secretToken': 'leak' } }
  for (const host of [undefined, { postMessage() {} }, { postMessage() {}, onMessage() { throw Error('offline') } }]) {
    const env = makeEnv({ host, golden })
    const b = env.bridge
    await assert.rejects(b.ready(), /Kettu/)
    assert.equal(b.stats().sentTotal, 0)
    assert.equal(env.w.localStorage.getItem('magpie.lastView'), null)
    assert.equal(env.w.localStorage.getItem('magpie.secretToken'), null)
    const icon = b.iconUrlSync('claude-color'), mask = b.iconMaskSync('claude-color')
    assert.match(icon, /^data:image\/svg\+xml/)
    assert.match(mask, /^data:image\/svg\+xml/)
    assert.notEqual(icon, mask)
    assert.ok(!decodeURIComponent(mask).includes('<rect'))
    assert.equal((await b.fetch('/api/state')).status, 502)
    assert.ok(!('mock' in b))
  }
})

test('share concurrent plain reads, not completed reads, writes, aborts or different queries/headers', async () => {
  const host = fakeHost((m, h) => h.reply(m, { status: 200, body: '{"rows":[]}' }))
  const { bridge: b } = makeEnv({ host })
  const read = (opts = {}) => b.fetch('/api/providers', opts)
  const [a, c] = await Promise.all([read(), read()])
  assert.equal(host.received.length, 1)
  ;(await a.json()).rows.push(1)
  assert.deepEqual(plain(await c.json()), { rows: [] }, 'callers own their parsed data')
  const post = { method: 'POST', body: '{}' }
  await Promise.all([read(), b.fetch('/api/providers?last=1'), read({ headers: { 'x-variant': '1' } }),
    read({ signal: new AbortController().signal }), read(post), read(post), read()])
  assert.equal(host.received.length, 8, 'no reuse across a mutation')
  const before = read()
  b.emitEvent('state', {})
  await Promise.all([before, read()])
  assert.equal(host.received.length, 10, 'a state event invalidates the pending snapshot')
})

test('no background dispatch or stale theme/locale, but in-flight control and errors are delivered once', async () => {
  const host = fakeHost(() => {})
  const env = makeEnv({ host })
  const seen = []
  env.w.__kgAppEvents = { theme: t => seen.push(t.mode), locale: l => seen.push(l) }
  const a = env.bridge.rpc('control', {}, { timeout: 40 }).then(x => seen.push(x))
  const b = env.bridge.bridge('command', {}, 40).catch(e => seen.push(e.message))
  env.document.hidden = true
  env.dispatchDoc('visibilitychange')
  host.setTheme({ mode: 'dark' })
  host.setTheme({ mode: 'light' })
  host.setLocale('en-US')
  host.setLocale('zh-CN')
  host.reply(host.received[0], 'done')
  host.replyError(host.received[1], 'denied')
  const c = env.bridge.fetch('/api/state')
  await wait(75)
  assert.equal(host.received.length, 2)
  assert.deepEqual(seen, [])
  assert.equal(env.document.documentElement.dataset.theme, undefined)
  env.document.hidden = false
  env.dispatchDoc('visibilitychange')
  await Promise.all([a, b])
  assert.deepEqual(seen.sort(), ['denied', 'done', 'light', 'zh'])
  host.reply(host.received[2], { body: '{}' })
  assert.equal((await c).status, 200)
})

test('icons share a flight, retain only a bounded hot set and release successful promises', async () => {
  const host = fakeHost((m, h) => h.reply(m, 'data:image/png,' + 'a'.repeat(90000)))
  const b = makeEnv({ host }).bridge
  const [x, y] = await Promise.all([b.iconUrl('first'), b.iconUrl('first')])
  assert.equal(x, y)
  assert.equal(host.received.length, 1)
  for (let i = 0; i < 35; ++i) await b.iconUrl('icon-' + i)
  await b.iconUrl('icon-34')
  assert.equal(host.received.length, 36)
  await b.iconUrl('first')
  assert.equal(host.received.length, 37, 'the first large data URL is not retained forever')
})

test('the sender waits for replies below the host outstanding cap, without losing controls', async () => {
  let release = false
  const host = fakeHost((m, h) => { if (release) h.reply(m, m.params.i) })
  const b = makeEnv({ host }).bridge
  const calls = Array.from({ length: 105 }, (_, i) => b.rpc('control', { i }))
  await wait(2150)
  assert.ok(host.received.length > 0 && host.received.length < 100)
  assert.equal(host.received.length + b.stats().queued, calls.length)
  release = true
  for (const m of host.received.slice()) host.reply(m, m.params.i)
  assert.deepEqual(await Promise.all(calls), Array.from({ length: calls.length }, (_, i) => i))
  assert.equal(b.stats().queued, 0)
})

test('oversized JSON is refused before it can stop the page', async () => {
  const host = fakeHost((m, h) => h.reply(m, {}))
  const b = makeEnv({ host }).bridge
  await assert.rejects(b.rpc('http.request', { body: '汉'.repeat(360000) }), /1 MB/)
  assert.equal(host.received.length, 0)
})


test('stopped listener gets one visible recheck; events and teardown invalidate old reads', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10000 })
  function panel() {
    const host = fakeHost(() => {})
    const env = makeEnv({ host })
    const events = new EventTarget()
    env.w.AbortController = AbortController
    env.w.addEventListener = events.addEventListener.bind(events)
    env.w.removeEventListener = events.removeEventListener.bind(events)
    const seen = []
    const update = state => seen.push(state.running)
    env.w.__kgAppEvents = { state: update }
    env.bridge.checkListener(update)
    return {
      seen,
      reads: () => host.received.filter(m => m.method === 'gateway.status'),
      reply: async (i, running, hostRecheck = false) => { host.reply(host.received[i], { running, hostRecheck }); await Promise.resolve() },
      event: running => env.bridge.emitEvent('state', { running }),
      hidden(value) { env.document.hidden = value; env.dispatchDoc('visibilitychange') },
      destroy: () => events.dispatchEvent(new Event('pagehide')),
    }
  }
  // A host-owned recovery survives suspension and needs no second page timer.
  const suspended = panel(), removed = panel(), visible = panel()
  for (const p of [suspended, removed, visible]) await p.reply(0, false, true)
  t.mock.timers.tick(300)
  suspended.hidden(true)
  removed.destroy()
  t.mock.timers.tick(500)
  suspended.event(true)
  assert.deepEqual(suspended.seen, [false])
  suspended.hidden(false)
  t.mock.timers.tick(1000)
  assert.deepEqual(suspended.seen, [false, true])
  for (const p of [suspended, removed, visible]) assert.equal(p.reads().length, 1)

  const slow = panel(), hidden = panel(), closed = panel(), live = panel()
  await live.reply(0, true)
  for (const p of [slow, hidden, closed]) await p.reply(0, false)
  hidden.hidden(true)
  closed.destroy()
  t.mock.timers.tick(500)
  assert.equal(slow.reads().length, 1)
  t.mock.timers.tick(200)
  assert.equal(slow.reads().length, 2)
  await slow.reply(1, false)
  t.mock.timers.tick(60000)
  assert.equal(slow.reads().length, 2, 'no permanent polling while down')
  assert.deepEqual(slow.seen, [false, false])
  slow.event(true)
  assert.equal(slow.seen.at(-1), true, 'later recovery still comes through the watcher')
  for (const p of [hidden, closed, live]) assert.equal(p.reads().length, 1)
  hidden.hidden(false)
  t.mock.timers.tick(1)
  assert.equal(hidden.reads().length, 2)
  hidden.event(true)
  await hidden.reply(1, false)
  assert.deepEqual(hidden.seen, [false, true], 'an old reply cannot undo recovery')
  const repeated = panel()
  await repeated.reply(0, false)
  t.mock.timers.tick(700)
  repeated.event(false)
  await repeated.reply(1, true)
  assert.equal(repeated.seen.at(-1), false, 'even an identical newer event invalidates a stale reply')
  const gone = panel()
  await gone.reply(0, false)
  t.mock.timers.tick(700)
  gone.destroy()
  await gone.reply(1, true)
  assert.deepEqual(gone.seen, [false])
})

test('migration check timeout is inconclusive, not proof of an interrupted import', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10000 })
  const host = fakeHost((msg, h) => { if (msg.method === 'uiState.get') h.reply(msg, {}) })
  const { bridge } = makeEnv({ host })
  const { migrationIssue } = await bridge.ready()
  t.mock.timers.tick(45001)
  assert.equal(await migrationIssue, 'check')
  assert.equal(host.received.at(-1).type, 'cancel')
  assert.equal(host.received.filter(msg => msg.method === 'migration').length, 1)
})

test('rate-limited cancel wakes while hidden but normal messages wait', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10000 })
  const host = fakeHost((msg, h) => { if (msg.method === 'fast') h.reply(msg, {}) })
  const env = makeEnv({ host })
  for (let i = 1; i < env.bridge.RATE_MAX_PER_WINDOW; i++) await env.bridge.rpc('fast')
  const ctrl = new AbortController()
  const draft = env.bridge.rpc('draft', {}, { signal: ctrl.signal })
  const reqId = host.received.at(-1).reqId
  ctrl.abort()
  env.document.hidden = true
  env.dispatchDoc('visibilitychange')
  await assert.rejects(draft, { name: 'AbortError' })
  const next = env.bridge.rpc('fast')
  assert.equal(host.received.at(-1).method, 'draft')
  t.mock.timers.tick(1200)
  assert.deepEqual(plain(host.received.at(-1)), { type: 'cancel', reqId })
  env.document.hidden = false
  env.dispatchDoc('visibilitychange')
  await next
  assert.equal(host.received.filter(m => m.type === 'cancel').length, 1)
})

test('hidden timeout frees the request and cancels now, but rejects on return', async t => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10000 })
  const host = fakeHost(() => {})
  const env = makeEnv({ host })
  let failure
  const result = env.bridge.rpc('sync').catch(e => { failure = e })
  env.document.hidden = true
  env.dispatchDoc('visibilitychange')
  t.mock.timers.tick(30001)
  await Promise.resolve()
  assert.equal(failure, undefined)
  assert.deepEqual(plain(host.received[1]), { type: 'cancel', reqId: host.received[0].reqId })
  host.reply(host.received[0], 'late')
  env.document.hidden = false
  env.dispatchDoc('visibilitychange')
  await result
  assert.match(failure.message, /timeout: sync/)
})

test('draft abort removes queued work, cancels only sent work and preserves AbortError', async () => {
  const host = fakeHost(() => {})
  const env = makeEnv({ host })
  const draft = signal => env.w.fetch('api/groups/draft', { method: 'POST', signal })
  env.document.hidden = true
  const queued = new AbortController()
  const q = draft(queued.signal)
  queued.abort()
  await assert.rejects(q, { name: 'AbortError' })
  assert.equal(env.bridge.stats().queued, 0)
  env.document.hidden = false
  env.dispatchDoc('visibilitychange')
  assert.equal(host.received.length, 0)
  const running = new AbortController()
  const active = draft(running.signal)
  running.abort()
  await assert.rejects(active, { name: 'AbortError' })
  assert.equal(host.received.length, 2)
  assert.deepEqual(plain(host.received[1]), { type: 'cancel', reqId: host.received[0].reqId })
  const timed = env.bridge.httpRequest({ path: '/api/groups/draft' }, { method: 'POST', timeout: 10 })
  await Promise.all([assert.rejects(timed, /timeout/), wait(25)])
  assert.equal(host.received[3].type, 'cancel')
  assert.equal(host.received[3].reqId, host.received[2].reqId)
})

test('chunk errors keep HTTP status and upstream cache headers on the page', async () => {
  const headers = { 'content-type': 'application/json', 'x-magpie-tag': 't', 'x-magpie-same': '1', 'x-magpie-delta': 'd' }
  const host = fakeHost((m, h) => h.reply(m, m.method === 'http.request'
    ? { status: 422, statusText: 'Unprocessable Entity', headers, chunked: true, transfer: 'T', bytes: 4, chunks: 2 }
    : { data: m.params.seq === 1 ? 'ba' : 'd!' }))
  const res = await makeEnv({ host }).w.fetch('api/state')
  assert.equal(res.ok, false)
  assert.equal(res.status, 422)
  assert.equal(res.statusText, 'Unprocessable Entity')
  assert.equal(await res.text(), 'bad!')
  for (const [k, v] of Object.entries(headers)) assert.equal(res.headers.get(k), v)
})

test('only a missing native dialog permits Downloads fallback; no file data crosses the page', async () => {
  const host = fakeHost((m, h) => {
    if (m.params.title === 'cancel') return h.reply(m, { canceled: true })
    if (m.params.title === 'error') return h.replyError(m, 'disk full')
    if (m.params.title === 'missing') return bridge.__onHostMessage({ type: 'rpc.result', reqId: m.reqId, ok: false, error: { code: -32601 } })
    h.reply(m, { ok: true, bytes: 2000000, path: 'picked' })
  })
  const { bridge } = makeEnv({ host })
  const save = title => bridge.nativeSaveExport('/api/usage/requests.csv', 'period=today', 'rows.csv', title)
  assert.equal((await save('ok')).bytes, 2000000)
  assert.equal((await save('cancel')).canceled, true)
  await assert.rejects(save('error'), /disk full/)
  assert.equal(await save('missing'), null)
  assert.ok(host.received.every(m => m.method === 'kettu.saveExport' && JSON.stringify(m).length < 512))
})

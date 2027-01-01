import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import { loadPlugin } from '@kettuai/plugin-api/testing'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const pluginDir = path.resolve(__dirname, '..')
// Assembled at runtime so marketplace secret scanners don't flag this fake key.
const TEST_LOOPBACK_KEY = ['sk', 'kgw', 'fixturekey0123456789abcdef012345'].join('-')

let reqCounter = 0

function makeGatewayState(overrides = {}) {
  return {
    running: true,
    version: '0.3.5',
    startedAt: 1766500000000,
    port: 18425,
    baseUrl: 'http://127.0.0.1:18425',
    lanEnabled: false,
    listenHost: '127.0.0.1',
    lanAddresses: ['192.168.1.23'],
    lanUrls: [],
    modelCount: 2,
    models: ['group/main', 'openai/gpt-5.2'],
    uptimeSec: 12,
    ...overrides,
  }
}

function makeExportInfo(protocol = 'anthropic', overrides = {}) {
  return {
    provider: {
      id: `kettu-gateway-${protocol}`,
      name: 'Kettu Gateway',
      protocol,
      baseUrl: 'http://127.0.0.1:18425',
      models: [
        { id: 'group/main', name: 'Main Group', contextWindow: 200000, reasoning: true },
        { id: 'openai/gpt-5.2', name: 'GPT-5.2', contextWindow: 400000, reasoning: true },
      ],
      keySetting: 'loopbackKey',
      auth: 'bearer',
    },
    loopbackKey: TEST_LOOPBACK_KEY,
    importLinks: {
      anthropic: 'kettu://provider/import?name=Kettu+Gateway&data=abc',
      chat: 'kettu://provider/import?name=Kettu+Gateway&data=def',
    },
    lanUrls: [],
    ...overrides,
  }
}

async function flushMicrotasks(rounds = 30) {
  for (let i = 0; i < rounds; i++) {
    await new Promise((resolve) => setImmediate(resolve))
  }
}

function createFakeGateway(handlers = {}) {
  return async (message, native) => {
    if (!message || typeof message !== 'object' || !message.id) return
    const handler = handlers[message.method]
    if (handler) {
      const outcome = await handler(message.params, message, native)
      if (outcome && outcome.__noReply) return
      if (outcome && outcome.__error) {
        await native.say({ jsonrpc: '2.0', id: message.id, error: outcome.__error })
        return
      }
      await native.say({ jsonrpc: '2.0', id: message.id, result: outcome })
      return
    }
    if (message.method === 'gateway.status') {
      await native.say({ jsonrpc: '2.0', id: message.id, result: makeGatewayState() })
      return
    }
    if (message.method === 'bridge.exportInfo') {
      const proto = message.params?.protocol || 'anthropic'
      await native.say({ jsonrpc: '2.0', id: message.id, result: makeExportInfo(proto) })
      return
    }
    if (message.method === 'bridge.uiState.get') {
      await native.say({ jsonrpc: '2.0', id: message.id, result: { state: {}, updatedAt: 1, bytes: 2 } })
      return
    }
    if (message.method === 'bridge.uiState.set') {
      await native.say({ jsonrpc: '2.0', id: message.id, result: { ok: true, bytes: 2, updatedAt: 2 } })
      return
    }
    if (message.method === 'bridge.icon') {
      await native.say({
        jsonrpc: '2.0',
        id: message.id,
        result: {
          ok: true,
          dataUrl: 'data:image/svg+xml;base64,PHN2Zy8+',
          sourceUrl: String(message.params?.url || ''),
        },
      })
      return
    }
    if (message.method === 'bridge.migration') {
      await native.say({ jsonrpc: '2.0', id: message.id, result: { report: { ok: true, migrated: false } } })
      return
    }
    if (message.method === 'http.request') {
      await native.say({
        jsonrpc: '2.0',
        id: message.id,
        result: { status: 200, headers: { 'content-type': 'application/json' }, body: '{}' },
      })
      return
    }
    if (message.method === 'bridge.loopbackKey') {
      await native.say({
        jsonrpc: '2.0',
        id: message.id,
        error: { code: -32601, message: 'method not found: bridge.loopbackKey' },
      })
      return
    }
    await native.say({
      jsonrpc: '2.0',
      id: message.id,
      error: { code: -32601, message: `method not found: ${message.method}` },
    })
  }
}

async function load(harnessOptions) {
  const harness = loadPlugin(pluginDir, harnessOptions)
  await flushMicrotasks()
  return harness
}

async function pageCall(harness, { type = 'rpc', method, params, reqId, frame = 'frame-1', locale = 'en', view = 'console' }) {
  const id = reqId || `p-${++reqCounter}`
  await harness.emit('ui.message', {
    view,
    params: {},
    locale,
    frame,
    message: { type, reqId: id, method, params },
  })
  await flushMicrotasks()
  const matches = harness.posted.filter((p) => p.frame === frame && p.message?.reqId === id)
  return matches[matches.length - 1]
}

async function sendNativeEvent(harness, method, params) {
  await harness.native.say({ jsonrpc: '2.0', method, params })
  await flushMicrotasks()
}

function postedEvents(harness) {
  return harness.posted.filter((p) => p.view === 'console' && p.message?.type === 'event')
}

function chunkedFixture(bodyText, chunkRaw) {
  const raw = Buffer.from(bodyText, 'utf8')
  const pieces = []
  for (let i = 0; i < raw.length; i += chunkRaw) pieces.push(raw.subarray(i, Math.min(raw.length, i + chunkRaw)))
  return { raw, pieces }
}

test('plugin package carries the MIT license and third-party notices', () => {
  const manifest = JSON.parse(fs.readFileSync(path.join(pluginDir, 'plugin.json'), 'utf8'))
  const license = fs.readFileSync(path.join(pluginDir, 'LICENSE'), 'utf8')
  const rootLicense = fs.readFileSync(path.resolve(pluginDir, '../LICENSE'), 'utf8')
  const notices = fs.readFileSync(path.join(pluginDir, 'THIRD_PARTY_NOTICES'), 'utf8')
  assert.equal(manifest.license, 'MIT')
  assert.equal(license, rootLicense, 'plugin/LICENSE must match the repository LICENSE')
  assert.match(license, /Copyright \(c\) 2026 FJCPC-EDU and Kettu Gateway contributors/)
  assert.match(license, /Copyright \(c\) 2026 yetone/)
  assert.match(license, /Permission is hereby granted, free of charge/)
  assert.match(notices, /magpie third-party notices/)
  assert.match(notices, /1\. Unicode CLDR 48\.0/)
  assert.match(notices, /third_party\/jsonschema/)
  assert.match(notices, /internal\/qoder/)
})

test('manifest, version and bundle meet Kettu plugin constraints', () => {
  const manifest = JSON.parse(fs.readFileSync(path.join(pluginDir, 'plugin.json'), 'utf8'))
  const pkg = JSON.parse(fs.readFileSync(path.join(pluginDir, 'package.json'), 'utf8'))
  assert.match(manifest.version, /^\d+\.\d+\.\d+$/)
  assert.equal(pkg.version, manifest.version)
  const lock = JSON.parse(fs.readFileSync(path.join(pluginDir, 'package-lock.json'), 'utf8'))
  assert.equal(lock.version, manifest.version)
  assert.equal(lock.packages[''].version, manifest.version)
  const ext = manifest.extensions['sh.kettu']
  assert.equal(ext.format, 1)
  assert.equal(ext.api, 1)
  assert.equal(ext.script, './sh.kettu/main.js')
  assert.equal(ext.background?.start, true)

  const bundleSize = fs.statSync(path.join(pluginDir, 'sh.kettu', 'main.js')).size
  assert.ok(bundleSize > 0 && bundleSize <= 256 * 1024, `bundle size ${bundleSize} must be <= 256 KiB`)

  const iconBuf = fs.readFileSync(path.join(pluginDir, 'assets', 'icon.png'))
  assert.ok(iconBuf.length <= 512 * 1024, 'icon must be <= 512 KB')
  assert.deepEqual([...iconBuf.subarray(0, 8)], [137, 80, 78, 71, 13, 10, 26, 10])
  assert.equal(iconBuf.readUInt32BE(16), 256)
  assert.equal(iconBuf.readUInt32BE(20), 256)

  // Sidebar.page slot and its monochrome SVG icon
  const sidebarSlot = ext.slots.find((s) => s.id === 'gateway-home')
  assert.ok(sidebarSlot)
  assert.equal(sidebarSlot.slot, 'sidebar.page')
  assert.equal(sidebarSlot.view, 'console')
  assert.equal(sidebarSlot.icon, './sh.kettu/sidebar-icon.svg')
  assert.equal(sidebarSlot.title?.en, 'Kettu Gateway')
  assert.equal(sidebarSlot.title?.['zh-CN'], 'Kettu 网关')
  const svgText = fs.readFileSync(path.resolve(pluginDir, sidebarSlot.icon), 'utf8')
  assert.ok(svgText.includes('<svg ') && svgText.includes('viewBox="0 0 24 24"'))
  assert.ok(svgText.includes('currentColor'))
  assert.ok(!svgText.toLowerCase().includes('<script'))

  // Views keep the same custom view entry and a non-pane/page fallback
  const consoleView = ext.views.find((v) => v.id === 'console')
  assert.equal(consoleView.kind, 'custom')
  assert.equal(consoleView.entry, './sh.kettu/ui/index.html')
  assert.equal(consoleView.pane, true)
  assert.equal(consoleView.page, undefined)
  const fallbackView = ext.views.find((v) => v.id === consoleView.fallback)
  assert.ok(fallbackView)
  assert.notEqual(fallbackView.kind, 'custom')
  assert.equal(fallbackView.page, undefined)
  assert.equal(fallbackView.pane, undefined)

  // Settings semantics stay: gatewayOrigin / loopbackKey / autoSyncProvider
  const settingsByKey = Object.fromEntries(ext.settings.filter((s) => s.type !== 'section').map((s) => [s.key, s]))
  assert.equal(settingsByKey.gatewayOrigin.type, 'url')
  assert.equal(settingsByKey.gatewayOrigin.default, 'http://127.0.0.1:18425')
  assert.equal(settingsByKey.loopbackKey.type, 'secret')
  assert.equal(settingsByKey.autoSyncProvider.type, 'boolean')
  assert.equal(settingsByKey.autoSyncProvider.default, true)

  // Permissions stay sufficient for providers, local origin, native and shell
  for (const perm of [
    'native',
    'background',
    'providers.read',
    'providers.register',
    'network.custom',
    'system.open',
    'system.clipboard',
  ]) {
    assert.ok(ext.permissions.includes(perm), `missing permission ${perm}`)
  }

  // Kettu validates every entry, even on Windows. Cross-compile targets
  // aren't local programs; Darwin in particular needs a packaged .app.
  assert.deepEqual(ext.native.programs, [
    { platform: 'win32', arch: 'x64', path: './sh.kettu/bin/kettu-gateway-win32-x64.exe' },
  ])
  assert.equal(ext.native.source, 'https://github.com/FJCPC-EDU/kettu-gateway')
  assert.equal(ext.native.start, 'demand')
  assert.equal(ext.native.headless, true)

  for (const locale of ['en', 'zh-CN']) {
    const about = manifest.locales?.[locale]?.about
    assert.equal(typeof about, 'string')
    assert.ok([...about].length <= 4000, `${locale}.about must be <= 4000 chars`)
  }
})

test('bootstraps native gateway, updates status line, and maps old RPCs out of the whitelist', async () => {
  const frames = []
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'bridge.exportInfo': (params, message) => {
        frames.push(message.method)
        return makeExportInfo(params?.protocol || 'anthropic')
      },
    }),
  })

  assert.equal(harness.native.running, true)
  assert.ok(harness.statuses.some((s) => typeof s === 'string' && s.includes(':18425')))
  const sentMethods = harness.native.sent.map((m) => m.method)
  assert.ok(sentMethods.includes('gateway.status'))
  assert.ok(!frames.includes('kettu.exportInfo'), 'internal exportInfo uses native bridge.exportInfo')

  for (const legacy of ['upstreams.list', 'groups.list', 'keys.list', 'logs.recent', 'oauth.start', 'gateway.updateServer']) {
    const reply = await pageCall(harness, { method: legacy, params: {} })
    assert.ok(reply, legacy)
    assert.equal(reply.message.type, 'rpc.result')
    assert.equal(reply.message.ok, false)
    assert.equal(reply.message.error.code, -32601)
  }
})

test('unknown method returns -32601 and missing method returns -32600 in the requested envelope', async () => {
  const harness = await load({ locale: 'zh-CN', nativeSend: createFakeGateway() })

  const rpcReply = await pageCall(harness, { method: 'nonexistent.method', reqId: 'p-bad' })
  assert.equal(rpcReply.message.type, 'rpc.result')
  assert.equal(rpcReply.message.ok, false)
  assert.equal(rpcReply.message.error.code, -32601)

  const bridgeReply = await pageCall(harness, {
    type: 'bridge',
    method: 'nope.bridge',
    reqId: 'p-bridge-bad',
    frame: 'frame-bridge',
  })
  assert.equal(bridgeReply.message.type, 'bridge.result')
  assert.equal(bridgeReply.message.ok, false)
  assert.equal(bridgeReply.message.error.code, -32601)

  const missing = await pageCall(harness, { method: '', reqId: 'p-missing' })
  assert.equal(missing.message.ok, false)
  assert.equal(missing.message.error.code, -32600)
})

test('http.request forwards params, returns inline results, and preserves native error codes/data', async () => {
  const received = []
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.request': (params, message) => {
        received.push(params)
        if (params.path === '/api/fail') {
          return { __error: { code: -32602, message: 'path is required', data: { field: 'path' } } }
        }
        return {
          status: 201,
          headers: { 'content-type': 'application/json', 'x-test': 'yes' },
          body: JSON.stringify({ ok: true, method: params.method }),
        }
      },
    }),
  })

  const reply = await pageCall(harness, {
    method: 'http.request',
    params: { method: 'POST', path: '/api/providers', query: { last: '1' }, body: '{"a":1}' },
    frame: 'frame-http',
  })
  assert.equal(reply.message.type, 'rpc.result')
  assert.equal(reply.message.ok, true)
  assert.equal(reply.message.result.status, 201)
  assert.equal(reply.message.result.headers['x-test'], 'yes')
  assert.deepEqual(JSON.parse(reply.message.result.body), { ok: true, method: 'POST' })
  assert.deepEqual(received[0], { method: 'POST', path: '/api/providers', query: { last: '1' }, body: '{"a":1}' })

  const failed = await pageCall(harness, {
    method: 'http.request',
    params: { method: 'GET', path: '/api/fail' },
  })
  assert.equal(failed.message.ok, false)
  assert.equal(failed.message.error.code, -32602)
  assert.equal(failed.message.error.message, 'path is required')
  assert.deepEqual(failed.message.error.data, { field: 'path' })

  const invalid = await pageCall(harness, { method: 'http.request', params: 'not-an-object' })
  assert.equal(invalid.message.ok, false)
  assert.equal(invalid.message.error.code, -32602)
})

test('http.request rejects frames over the 1 MB message limit before native.send', async () => {
  const harness = await load({ locale: 'en', nativeSend: createFakeGateway() })
  const before = harness.native.sent.length
  const huge = 'x'.repeat(1024 * 1024)
  const reply = await pageCall(harness, {
    method: 'http.request',
    params: { method: 'POST', path: '/api/big', body: huge },
  })
  assert.equal(reply.message.ok, false)
  assert.equal(reply.message.error.code, -32602)
  assert.match(reply.message.error.message, /1 MB/)
  assert.equal(harness.native.sent.length, before, 'oversized frame must not reach native.send')
})

test('oversized native reply is replaced with a small -32000 error reply', async () => {
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.request': () => ({ status: 200, headers: {}, body: 'y'.repeat(1024 * 1024) }),
    }),
  })
  const reply = await pageCall(harness, { method: 'http.request', params: { method: 'GET', path: '/api/huge' } })
  assert.equal(reply.message.ok, false)
  assert.equal(reply.message.error.code, -32000)
  assert.match(reply.message.error.message, /1 MB/)
})

test('both outgoing envelopes count UTF-8 bytes after JSON escaping', async () => {
  const text = '汉\n"'.repeat(145000)
  const harness = await load({ nativeSend: createFakeGateway({
    'http.request': () => ({ status: 200, headers: {}, body: text }),
  }) })
  const before = harness.native.sent.length
  const request = await pageCall(harness, { method: 'http.request', params: { method: 'POST', path: '/api/big', body: text } })
  assert.equal(request?.message.error?.code, -32602)
  assert.equal(harness.native.sent.length, before)
  const response = await pageCall(harness, { method: 'http.request', params: { path: '/api/big' } })
  assert.equal(response?.message.error?.code, -32000)
  assert.ok(Buffer.byteLength(JSON.stringify(response.message)) < 512)
})

test('host rejection of a page reply yields a small error for the same frame, never the rejected content', async () => {
  const harness = await load({ nativeSend: createFakeGateway() })
  const listeners = {}, posts = []
  harness.exports.init({
    on: (name, fn) => { listeners[name] = fn },
    async call(name, value, target) {
      if (name === 'native.send') {
        listeners['native.message']({ message: { id: value.id, result: value.method === 'gateway.status' ? makeGatewayState() : { body: 'private-marker' } } })
      }
      if (name === 'ui.postMessage' && value.reqId === 'failed-post') {
        posts.push({ value, target })
        if (posts.length === 1) throw new Error('private-marker')
      }
    },
  })
  await flushMicrotasks()
  assert.equal(listeners['ui.message']({ frame: 'frame-x', message: { type: 'rpc', reqId: 'failed-post', method: 'http.request', params: { path: '/api/test' } } }), undefined)
  await flushMicrotasks()
  assert.equal(posts.length, 2)
  assert.equal(posts[1].target.frame, 'frame-x')
  assert.equal(posts[1].value.error.code, -32000)
  assert.doesNotMatch(JSON.stringify([posts[1], harness.logs]), /private-marker/)
})

test('http.chunk maps 1-based page seq to 0-based native seq, decodes base64, and carries split UTF-8 across chunks', async () => {
  const chunkRaw = 8
  const body = 'aaaaaaa\u4f60\u597d\ud83d\ude00-tail-z'
  const { raw, pieces } = chunkedFixture(body, chunkRaw)
  const nativeSeqs = []
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.request': () => ({
        chunked: true,
        transfer: 't-1',
        bytes: raw.length,
        chunks: pieces.length,
      }),
      'http.chunk': (params) => {
        nativeSeqs.push(params.seq)
        if (params.transfer !== 't-1') return { __error: { code: -32002, message: 'transfer not found' } }
        if (!Number.isInteger(params.seq) || params.seq < 0 || params.seq >= pieces.length) {
          return { __error: { code: -32602, message: 'chunk seq out of range' } }
        }
        return {
          transfer: 't-1',
          seq: params.seq,
          data: pieces[params.seq].toString('base64'),
          last: params.seq === pieces.length - 1,
          chunks: pieces.length,
          bytes: raw.length,
        }
      },
    }),
  })

  const metaReply = await pageCall(harness, { method: 'http.request', params: { method: 'GET', path: '/api/big' } })
  assert.equal(metaReply.message.ok, true)
  assert.deepEqual(metaReply.message.result, {
    chunked: true,
    transfer: 't-1',
    bytes: raw.length,
    chunks: pieces.length,
  })

  // Page's first round asks seq 1..chunks concurrently (1-based).
  const replies = await Promise.all(
    Array.from({ length: pieces.length }, (_, i) =>
      pageCall(harness, {
        method: 'http.chunk',
        params: { transfer: 't-1', seq: i + 1 },
        reqId: `chunk-1-${i}`,
      }),
    ),
  )
  for (const reply of replies) {
    assert.equal(reply.message.type, 'rpc.result')
    assert.equal(reply.message.ok, true)
    assert.equal(typeof reply.message.result.data, 'string')
  }
  const joined = replies.map((r) => r.message.result.data).join('')
  assert.equal(joined, body)
  assert.equal(Buffer.byteLength(joined, 'utf8'), raw.length)
  assert.deepEqual([...new Set(nativeSeqs)].sort((a, b) => a - b), pieces.map((_, i) => i))
  assert.equal(nativeSeqs.length, pieces.length, 'each native chunk is fetched once despite carry lookups')
})

test('http.chunk also accepts 0-based seq and plain-text chunk payloads', async () => {
  const body = '\u4e2d\u6587-0based-content'
  const { raw, pieces } = chunkedFixture(body, 5)
  const nativeSeqs = []
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.chunk': (params) => {
        nativeSeqs.push(params.seq)
        if (params.transfer === 'plain') return { data: 'plain-text-chunk' }
        if (params.seq < 0 || params.seq >= pieces.length) {
          return { __error: { code: -32602, message: 'out of range' } }
        }
        return {
          transfer: params.transfer,
          seq: params.seq,
          data: pieces[params.seq].toString('base64'),
          last: params.seq === pieces.length - 1,
          chunks: pieces.length,
          bytes: raw.length,
        }
      },
    }),
  })

  const parts = []
  for (let s = 0; s < pieces.length; s++) {
    const reply = await pageCall(harness, {
      method: 'http.chunk',
      params: { transfer: 't-0', seq: s },
      reqId: `chunk-0-${s}`,
    })
    assert.equal(reply.message.ok, true)
    assert.equal(reply.message.result.seq, s)
    parts.push(reply.message.result.data)
  }
  assert.equal(parts.join(''), body)
  assert.deepEqual(nativeSeqs, pieces.map((_, i) => i))

  const plain = await pageCall(harness, {
    method: 'http.chunk',
    params: { transfer: 'plain', seq: 0 },
    reqId: 'chunk-plain',
  })
  assert.equal(plain.message.ok, true)
  assert.equal(plain.message.result.data, 'plain-text-chunk')
})

test('http.chunk supports the page 0-based fallback after a first-round failure without corrupting chunks', async () => {
  const body = 'fallback-body-\u00e9\u4f60\u597d-end'
  const { raw, pieces } = chunkedFixture(body, 7)
  let failedOnce = false
  const nativeCalls = []
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.chunk': (params) => {
        nativeCalls.push(params.seq)
        if (params.seq === 1 && !failedOnce) {
          failedOnce = true
          return { __error: { code: -32000, message: 'transient chunk error' } }
        }
        return {
          transfer: params.transfer,
          seq: params.seq,
          data: pieces[params.seq].toString('base64'),
          last: params.seq === pieces.length - 1,
          chunks: pieces.length,
          bytes: raw.length,
        }
      },
    }),
  })

  // First round (1..N): native seq 1 fails once, so the page rejects.
  const firstRound = await Promise.all(
    Array.from({ length: pieces.length }, (_, i) =>
      pageCall(harness, {
        method: 'http.chunk',
        params: { transfer: 't-fallback', seq: i + 1 },
        reqId: `fallback-first-${i}`,
      }),
    ),
  )
  assert.ok(firstRound.some((r) => r.message.ok === false))

  // Page retries from 0..N-1; Tier 2 switches that transfer to 0-based.
  const second = []
  for (let s = 0; s < pieces.length; s++) {
    const reply = await pageCall(harness, {
      method: 'http.chunk',
      params: { transfer: 't-fallback', seq: s },
      reqId: `fallback-second-${s}`,
    })
    assert.equal(reply.message.ok, true)
    second.push(reply.message.result.data)
  }
  assert.equal(second.join(''), body)
  assert.ok(nativeCalls.includes(1) && nativeCalls.includes(0))
})

test('http.chunk rejects malformed params and maps native chunk errors', async () => {
  const harness = await load({
    locale: 'zh-CN',
    nativeSend: createFakeGateway({
      'http.chunk': (params) => ({ __error: { code: -32002, message: 'transfer not found: ' + params.transfer } }),
    }),
  })

  const missing = await pageCall(harness, { method: 'http.chunk', params: {} })
  assert.equal(missing.message.ok, false)
  assert.equal(missing.message.error.code, -32602)
  assert.equal(missing.message.error.data.field, 'transfer')

  const badSeq = await pageCall(harness, { method: 'http.chunk', params: { transfer: 't', seq: -1 } })
  assert.equal(badSeq.message.ok, false)
  assert.equal(badSeq.message.error.code, -32602)

  const notFound = await pageCall(harness, { method: 'http.chunk', params: { transfer: 'missing', seq: 0 } })
  assert.equal(notFound.message.ok, false)
  assert.equal(notFound.message.error.code, -32002)
  assert.match(notFound.message.error.message, /transfer not found/)
})

test('http.chunk page result stays under 1 MB with a full 384 KiB native chunk', async () => {
  const chunkRaw = 384 * 1024
  const body = '{"data":"' + 'x'.repeat(chunkRaw) + '"}'
  const { raw, pieces } = chunkedFixture(body, chunkRaw)
  assert.equal(pieces.length, 2)
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.chunk': (params) => ({
        transfer: 'big',
        seq: params.seq,
        data: pieces[params.seq].toString('base64'),
        last: params.seq === pieces.length - 1,
        chunks: pieces.length,
        bytes: raw.length,
      }),
    }),
  })
  const parts = []
  for (let s = 0; s < pieces.length; s++) {
    const reply = await pageCall(harness, {
      method: 'http.chunk',
      params: { transfer: 'big', seq: s + 1 },
      reqId: `big-${s}`,
    })
    assert.equal(reply.message.ok, true)
    assert.ok(JSON.stringify(reply.message).length < 1024 * 1024, 'chunk message must stay under 1 MB')
    parts.push(reply.message.result.data)
  }
  assert.equal(parts.join(''), body)
})

test('RPC timeout rejects pending request with -32000 and clears timer', async () => {
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'bridge.exportInfo': () => ({ __noReply: true }),
    }),
  })
  const emitPromise = harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-timeout',
    message: { type: 'rpc', reqId: 'p-timeout', method: 'bridge.exportInfo', params: { protocol: 'chat' } },
  })
  await flushMicrotasks()
  await harness.advance(44000)
  await flushMicrotasks()
  assert.equal(
    harness.posted.filter((p) => p.message?.reqId === 'p-timeout').length,
    0,
    '45 s default timeout has not fired yet at 44 s',
  )
  await harness.advance(1100)
  await emitPromise
  await flushMicrotasks()

  const reply = harness.posted.find((p) => p.frame === 'frame-timeout' && p.message?.reqId === 'p-timeout')
  assert.ok(reply)
  assert.equal(reply.message.ok, false)
  assert.equal(reply.message.error.code, -32000)
  assert.match(reply.message.error.message, /timeout/i)
  assert.equal(reply.message.error.data.method, 'bridge.exportInfo')
  assert.equal(harness.exports.DEFAULT_RPC_TIMEOUT_MS, 45000)
  assert.equal(harness.exports.HTTP_RPC_TIMEOUT_MS, 120000)
})

test('http.request uses the longer HTTP timeout instead of the 45 s control timeout', async () => {
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.request': () => ({ __noReply: true }),
    }),
  })
  const emitPromise = harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-http-timeout',
    message: { type: 'rpc', reqId: 'p-http-timeout', method: 'http.request', params: { path: '/api/slow' } },
  })
  await flushMicrotasks()
  await harness.advance(60000)
  await flushMicrotasks()
  assert.equal(
    harness.posted.filter((p) => p.message?.reqId === 'p-http-timeout').length,
    0,
    'http.request must outlive the page 60 s timeout window',
  )
  await harness.advance(61000)
  await emitPromise
  await flushMicrotasks()
  const reply = harness.posted.find((p) => p.message?.reqId === 'p-http-timeout')
  assert.ok(reply)
  assert.equal(reply.message.ok, false)
  assert.equal(reply.message.error.code, -32000)
  assert.match(reply.message.error.message, /timeout/i)
})

test('ui.message answers at once and a slow RPC never blocks later page messages', async () => {
  let releaseSlow
  const slowGate = new Promise((resolve) => { releaseSlow = resolve })
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.request': async (params) => {
        if (params.path === '/api/plugins/github') {
          await slowGate
          return { status: 200, headers: {}, body: '{"slow":true}' }
        }
        return { status: 200, headers: {}, body: '{"fast":true}' }
      },
    }),
  })
  const slowEmit = harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-slow',
    message: { type: 'rpc', reqId: 'p-slow', method: 'http.request', params: { method: 'GET', path: '/api/plugins/github' } },
  })
  // Kettu's PluginFrames.say() serializes a page's ui.message calls and
  // awaits the listener's returned promise before delivering the next one
  // (up to 115 s each). The listener must hand back at once instead.
  const returned = await Promise.race([
    slowEmit.then(() => 'returned'),
    new Promise((resolve) => setTimeout(() => resolve('blocked'), 50)),
  ])
  assert.equal(returned, 'returned', 'ui.message must not return the RPC promise')
  await flushMicrotasks()
  assert.equal(harness.posted.find((p) => p.message?.reqId === 'p-slow'), undefined, 'slow RPC is still pending')
  // The next click (masking load, a settings save, ...) is served while the
  // slow gateway call is still out.
  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-slow',
    message: { type: 'rpc', reqId: 'p-fast', method: 'http.request', params: { method: 'GET', path: '/api/masking/summary' } },
  })
  await flushMicrotasks()
  const fast = harness.posted.find((p) => p.message?.reqId === 'p-fast')
  assert.ok(fast, 'later message must be answered while the slow RPC is pending')
  assert.equal(fast.message.ok, true)
  assert.equal(JSON.parse(fast.message.result.body).fast, true)
  assert.equal(harness.posted.find((p) => p.message?.reqId === 'p-slow'), undefined, 'slow RPC reply waits for its own result')
  releaseSlow()
  await flushMicrotasks()
  const slow = harness.posted.find((p) => p.message?.reqId === 'p-slow')
  assert.ok(slow, 'slow RPC still answers through reqId when it resolves')
  assert.equal(slow.message.ok, true)
  assert.equal(JSON.parse(slow.message.result.body).slow, true)
})

test('native.exited rejects pending RPCs, marks stopped, badges, refreshes views and emits state', async () => {
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.request': () => ({ __noReply: true }),
    }),
  })
  const emitPromise = harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-exit',
    message: { type: 'rpc', reqId: 'p-exit', method: 'http.request', params: { method: 'GET', path: '/api/state' } },
  })
  await flushMicrotasks()

  await harness.native.exit({ outcome: 'ended', exitCode: 1 })
  await emitPromise
  await flushMicrotasks()

  const rpcReply = harness.posted.find((p) => p.frame === 'frame-exit' && p.message?.reqId === 'p-exit')
  assert.ok(rpcReply)
  assert.equal(rpcReply.message.ok, false)
  assert.equal(rpcReply.message.error.code, -32000)
  assert.match(rpcReply.message.error.message, /exited/i)
  assert.equal(rpcReply.message.error.data.outcome, 'ended')

  const stateEvents = postedEvents(harness).filter((p) => p.message.event === 'state')
  assert.ok(stateEvents.length >= 1)
  const lastState = stateEvents[stateEvents.length - 1]
  assert.equal(lastState.message.data.running, false)
  assert.equal(lastState.message.data.exitOutcome, 'ended')
  assert.equal(harness.statuses.at(-1), 'Stopped')
  assert.equal(harness.badges.get('gateway-home'), true)
  assert.ok(harness.refreshes.length >= 1)
})

test('state/usage/plugin.install/migration.done events map to page events and update host state', async () => {
  const harness = await load({
    locale: 'en',
    settings: { gatewayOrigin: 'http://127.0.0.1:18425', autoSyncProvider: false },
    nativeSend: createFakeGateway(),
  })

  await sendNativeEvent(harness, 'event.state', makeGatewayState({ modelCount: 3, models: ['a', 'b', 'c'] }))
  const stateEvents = postedEvents(harness).filter((p) => p.message.event === 'state')
  assert.equal(stateEvents.length, 1)
  assert.equal(stateEvents[0].message.type, 'event')
  assert.equal(stateEvents[0].message.data.modelCount, 3)
  assert.ok(harness.statuses.at(-1).includes('3 models'))
  assert.ok(harness.refreshes.length >= 1)

  await sendNativeEvent(harness, 'event.usage', { at: 1, record: { model: 'gpt-x' } })
  await harness.advance(110)
  await sendNativeEvent(harness, 'event.plugin.install', { at: 2, count: 2, plugins: [] })
  await harness.advance(110)
  await sendNativeEvent(harness, 'event.migration.done', { ok: true, migrated: true })
  await harness.advance(110)
  await sendNativeEvent(harness, 'event.unknown', { ignored: true })
  await harness.advance(110)

  const events = postedEvents(harness).map((p) => p.message.event)
  assert.ok(events.includes('usage'))
  assert.ok(events.includes('plugin.install'))
  assert.ok(events.includes('migration.done'))
  assert.ok(!events.includes('unknown'))
  const usage = postedEvents(harness).find((p) => p.message.event === 'usage')
  assert.deepEqual(usage.message.data, { at: 1, record: { model: 'gpt-x' } })
})

test('events coalesce by name and flush at most 10 per second', async () => {
  const harness = await load({
    locale: 'en',
    settings: { autoSyncProvider: false },
    nativeSend: createFakeGateway(),
  })

  // Burst of 30 usage events: first immediate, trailing one coalesced later.
  for (let i = 0; i < 30; i++) {
    await harness.native.say({ jsonrpc: '2.0', method: 'event.usage', params: { n: i } })
  }
  await flushMicrotasks()
  let usageEvents = postedEvents(harness).filter((p) => p.message.event === 'usage')
  assert.equal(usageEvents.length, 1)
  assert.equal(usageEvents[0].message.data.n, 0)
  await harness.advance(120)
  usageEvents = postedEvents(harness).filter((p) => p.message.event === 'usage')
  assert.equal(usageEvents.length, 2)
  assert.equal(usageEvents[1].message.data.n, 29)
  await harness.advance(300)
  assert.equal(postedEvents(harness).filter((p) => p.message.event === 'usage').length, 2)

  // Sustained mixed burst over ~900 ms stays within 10 events per second.
  await harness.advance(300)
  const before = postedEvents(harness).length
  for (let round = 0; round < 9; round++) {
    await harness.native.say({ jsonrpc: '2.0', method: 'event.state', params: makeGatewayState({ modelCount: round }) })
    await harness.native.say({ jsonrpc: '2.0', method: 'event.usage', params: { round } })
    await harness.native.say({ jsonrpc: '2.0', method: 'event.plugin.install', params: { round } })
    await harness.advance(100)
  }
  const emitted = postedEvents(harness).slice(before)
  assert.ok(emitted.length >= 1 && emitted.length <= 10, `900 ms burst emitted ${emitted.length} events (max 10/s)`)
  await harness.advance(400)
  const allEmitted = postedEvents(harness).slice(before)
  const lastState = allEmitted.filter((p) => p.message.event === 'state').at(-1)
  assert.equal(lastState.message.data.modelCount, 8, 'coalesced state carries latest payload')
})

test('exportInfo sync copies the loopback key, validates origin, registers and updates the provider', async () => {
  const harness = await load({
    locale: 'zh-CN',
    settings: { gatewayOrigin: 'http://127.0.0.1:18425', autoSyncProvider: false },
    secrets: {},
    nativeSend: createFakeGateway(),
  })

  // 1. Missing secret -> copies loopbackKey & shows toast
  const first = await pageCall(harness, {
    method: 'kettu.syncRegisteredProvider',
    params: { protocol: 'chat' },
    frame: 'frame-sync',
  })
  assert.equal(first.message.ok, true)
  assert.equal(first.message.result.synced, false)
  assert.equal(first.message.result.needsLoopbackKey, true)
  assert.equal(first.message.result.copiedKey, true)
  assert.equal(harness.clipboard(), TEST_LOOPBACK_KEY)
  assert.ok(harness.toasts.length >= 1)
  assert.equal(harness.providers.size, 0)

  // 2. Set secret -> sync registers provider using bridge.exportInfo
  harness.setSecret('loopbackKey', TEST_LOOPBACK_KEY)
  const second = await pageCall(harness, {
    method: 'kettu.syncRegisteredProvider',
    params: { protocol: 'chat' },
  })
  assert.equal(second.message.ok, true)
  assert.equal(second.message.result.synced, true)
  assert.equal(second.message.result.updated, false)
  const provider = harness.providers.get('kettu-gateway-chat')
  assert.ok(provider)
  assert.equal(provider.baseUrl, 'http://127.0.0.1:18425')
  assert.equal(provider.keySetting, 'loopbackKey')
  assert.equal(provider.auth, 'bearer')
  assert.equal(provider.protocol, 'chat')
  assert.equal(provider.models.length, 2)

  // 3. Second sync calls providers.update
  const third = await pageCall(harness, {
    method: 'kettu.syncRegisteredProvider',
    params: { protocol: 'chat' },
  })
  assert.equal(third.message.ok, true)
  assert.equal(third.message.result.synced, true)
  assert.equal(third.message.result.updated, true)
})

test('exportInfo sync detects mismatched gatewayOrigin and empty model list', async () => {
  const originHarness = await load({
    locale: 'en',
    settings: { gatewayOrigin: 'http://127.0.0.1:19999', autoSyncProvider: false },
    secrets: { loopbackKey: TEST_LOOPBACK_KEY },
    nativeSend: createFakeGateway(),
  })
  const mismatch = await pageCall(originHarness, { method: 'kettu.syncRegisteredProvider' })
  assert.equal(mismatch.message.ok, true)
  assert.equal(mismatch.message.result.synced, false)
  assert.equal(mismatch.message.result.needsGatewayOrigin, true)
  assert.equal(mismatch.message.result.expectedOrigin, 'http://127.0.0.1:18425')
  assert.equal(originHarness.providers.size, 0)

  const emptyHarness = await load({
    locale: 'en',
    settings: { gatewayOrigin: 'http://127.0.0.1:18425', autoSyncProvider: false },
    secrets: { loopbackKey: TEST_LOOPBACK_KEY },
    nativeSend: createFakeGateway({
      'bridge.exportInfo': (params) => {
        const info = makeExportInfo(params?.protocol || 'anthropic')
        info.provider.models = []
        return info
      },
    }),
  })
  const empty = await pageCall(emptyHarness, { method: 'kettu.syncRegisteredProvider' })
  assert.equal(empty.message.ok, true)
  assert.equal(empty.message.result.synced, false)
  assert.equal(empty.message.result.noModels, true)
  assert.equal(emptyHarness.providers.size, 0)
})

test('exportInfo falls back to kettu.exportInfo when native only exposes the old name', async () => {
  const calls = []
  const harness = await load({
    locale: 'en',
    settings: { gatewayOrigin: 'http://127.0.0.1:18425', autoSyncProvider: false },
    secrets: { loopbackKey: TEST_LOOPBACK_KEY },
    nativeSend: createFakeGateway({
      'bridge.exportInfo': () => {
        calls.push('bridge.exportInfo')
        return { __error: { code: -32601, message: 'method not found: bridge.exportInfo' } }
      },
      'kettu.exportInfo': (params) => {
        calls.push('kettu.exportInfo')
        return makeExportInfo(params?.protocol || 'anthropic')
      },
    }),
  })

  const pageReply = await pageCall(harness, {
    method: 'kettu.exportInfo',
    params: { protocol: 'gemini' },
  })
  assert.equal(pageReply.message.ok, true)
  assert.equal(pageReply.message.result.provider.id, 'kettu-gateway-gemini')
  assert.deepEqual(calls, ['bridge.exportInfo', 'kettu.exportInfo'])

  calls.length = 0
  const syncReply = await pageCall(harness, { method: 'kettu.syncRegisteredProvider', params: { protocol: 'gemini' } })
  assert.equal(syncReply.message.ok, true)
  assert.equal(syncReply.message.result.synced, true)
  assert.ok(harness.providers.has('kettu-gateway-gemini'))
  assert.deepEqual(calls, ['bridge.exportInfo', 'kettu.exportInfo'])
})

test('page exportInfo accepts kettu.exportInfo / bridge.exportInfo / exportInfo and returns the native shape', async () => {
  const called = []
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'bridge.exportInfo': (params) => {
        called.push(params.protocol)
        return makeExportInfo(params.protocol, { lanUrls: ['http://192.168.1.23:18425'] })
      },
    }),
  })

  for (const [i, method] of ['kettu.exportInfo', 'bridge.exportInfo', 'exportInfo'].entries()) {
    const reply = await pageCall(harness, { method, params: { protocol: 'responses' }, reqId: `p-export-${i}` })
    assert.equal(reply.message.ok, true)
    assert.equal(reply.message.result.provider.id, 'kettu-gateway-responses')
    assert.equal(reply.message.result.loopbackKey, TEST_LOOPBACK_KEY)
    assert.deepEqual(reply.message.result.lanUrls, ['http://192.168.1.23:18425'])
    assert.ok(reply.message.result.importLinks.anthropic)
  }
  assert.deepEqual(called, ['responses', 'responses', 'responses'])
})

test('auto-sync registers the provider on state events and settings.changed, and respects autoSyncProvider=false', async () => {
  const harness = await load({
    locale: 'en',
    settings: { gatewayOrigin: 'http://127.0.0.1:18425', autoSyncProvider: true },
    secrets: { loopbackKey: TEST_LOOPBACK_KEY },
    nativeSend: createFakeGateway(),
  })
  assert.equal(harness.providers.size, 0)

  await sendNativeEvent(harness, 'event.state', makeGatewayState({ modelCount: 3 }))
  await flushMicrotasks(20)
  assert.ok(harness.providers.has('kettu-gateway-anthropic'), 'state event triggers autoSync')

  // settings.changed forwards host.settings and retries the sync
  harness.providers.delete('kettu-gateway-anthropic')
  await harness.emit('settings.changed', { key: 'loopbackKey', secret: true, value: null })
  await flushMicrotasks(20)
  const hostEvent = postedEvents(harness).find((p) => p.message.event === 'host.settings')
  assert.ok(hostEvent)
  assert.deepEqual(hostEvent.message.data, { key: 'loopbackKey', secret: true, value: null })
  assert.ok(harness.providers.has('kettu-gateway-anthropic'), 'settings.changed retries autoSync')

  const disabled = await load({
    locale: 'en',
    settings: { gatewayOrigin: 'http://127.0.0.1:18425', autoSyncProvider: false },
    secrets: { loopbackKey: TEST_LOOPBACK_KEY },
    nativeSend: createFakeGateway(),
  })
  await sendNativeEvent(disabled, 'event.state', makeGatewayState())
  await disabled.emit('settings.changed', { key: 'gatewayOrigin', secret: false, value: 'http://127.0.0.1:18425' })
  await flushMicrotasks(20)
  assert.equal(disabled.providers.size, 0)
})

test('bridge uiState.get/set map native shapes to the page bridge protocol', async () => {
  const sent = []
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'bridge.uiState.get': (params) => {
        sent.push({ method: 'get', params })
        if (params.key) return { key: params.key, value: 'providers', updatedAt: 55 }
        return {
          state: { 'magpie.lastView': 'providers', 'magpie.pluginTab': 'builtin', 'magpie.secretToken': 'x' },
          updatedAt: 42,
          bytes: 100,
        }
      },
      'bridge.uiState.set': (params) => {
        sent.push({ method: 'set', params })
        return { ok: true, bytes: 77, updatedAt: 99 }
      },
    }),
  })

  const all = await pageCall(harness, { type: 'bridge', method: 'uiState.get', params: {}, frame: 'frame-ui' })
  assert.equal(all.message.type, 'bridge.result')
  assert.equal(all.message.ok, true)
  assert.deepEqual(all.message.result.values, {
    'magpie.lastView': 'providers',
    'magpie.pluginTab': 'builtin',
    'magpie.secretToken': 'x',
  })
  assert.equal(all.message.result.updatedAt, 42)

  const one = await pageCall(harness, {
    type: 'bridge',
    method: 'uiState.get',
    params: { key: 'magpie.lastView' },
  })
  assert.equal(one.message.ok, true)
  assert.deepEqual(one.message.result, { key: 'magpie.lastView', value: 'providers', updatedAt: 55 })

  const set = await pageCall(harness, {
    type: 'bridge',
    method: 'uiState.set',
    params: { key: 'magpie.lastView', value: 'routing' },
  })
  assert.equal(set.message.ok, true)
  assert.equal(set.message.result.ok, true)
  assert.equal(set.message.result.saved, true)
  assert.equal(set.message.result.bytes, 77)

  const del = await pageCall(harness, {
    type: 'bridge',
    method: 'uiState.set',
    params: { key: 'magpie.nav' },
  })
  assert.equal(del.message.ok, true)

  assert.deepEqual(sent[0].params, {})
  assert.deepEqual(sent[1].params, { key: 'magpie.lastView' })
  assert.deepEqual(sent[2].params, { key: 'magpie.lastView', value: 'routing' })
  assert.deepEqual(sent[3].params, { key: 'magpie.nav', value: null })
})

test('host-only stopped reads recover once without a state event and allow settings sync', async () => {
  for (const entry of ['view.data', 'background.wake']) {
    let running = true
    const harness = await load({
      settings: { gatewayOrigin: 'http://127.0.0.1:18425', autoSyncProvider: true },
      secrets: { loopbackKey: TEST_LOOPBACK_KEY },
      nativeSend: createFakeGateway({ 'gateway.status': () => makeGatewayState({ running }) }),
    })
    const count = method => harness.native.sent.filter(m => m.method === method).length
    const read = () => entry === 'view.data' ? harness.hook(entry, { view: 'status' }) : harness.emit(entry, {})
    const change = () => harness.emit('settings.changed', { key: 'gatewayOrigin' })
    running = false
    await read()
    assert.equal(harness.badges.get('gateway-home'), true)
    const stopped = count('gateway.status')
    running = true
    await harness.advance(500)
    assert.equal(count('gateway.status'), stopped)
    await harness.advance(4500)
    assert.equal(count('gateway.status'), stopped + 1, entry)
    assert.equal(harness.badges.has('gateway-home'), false)
    assert.ok(harness.statuses.at(-1).includes(':18425'))
    assert.equal(count('bridge.exportInfo'), 0, 'a status read alone must not register')
    await change()
    await flushMicrotasks()
    assert.equal(count('bridge.exportInfo'), 1)
    assert.ok(harness.providers.has('kettu-gateway-anthropic'))

    running = false
    await read()
    await read()
    const before = count('gateway.status')
    await harness.advance(60000)
    assert.equal(count('gateway.status'), before + 1, 'one shared retry, no polling while stopped')
    assert.equal(harness.badges.get('gateway-home'), true)
    await change()
    await flushMicrotasks()
    assert.equal(count('bridge.exportInfo'), 1, 'genuinely stopped listener cannot sync')
  }
})

test('settings changes during the stopped window coalesce and a newer status invalidates a late retry', async () => {
  let state = makeGatewayState()
  const harness = await load({
    settings: { gatewayOrigin: state.baseUrl, autoSyncProvider: true }, secrets: { loopbackKey: TEST_LOOPBACK_KEY },
    nativeSend: createFakeGateway({ 'gateway.status': () => state }),
  })
  const reads = () => harness.native.sent.filter(m => m.method === 'gateway.status')
  const syncs = () => harness.native.sent.filter(m => m.method === 'bridge.exportInfo').length
  const wake = () => harness.emit('background.wake', {})
  state = makeGatewayState({ running: false })
  await wake()
  for (const key of ['loopbackKey', 'gatewayOrigin']) await harness.emit('settings.changed', { key })
  assert.equal(syncs(), 0)
  state = makeGatewayState()
  await harness.advance(1000)
  assert.equal(syncs(), 1)
  assert.equal(harness.badges.has('gateway-home'), false)

  for (const by of ['read', 'event']) {
    state = makeGatewayState({ running: false })
    await wake()
    const n = reads().length
    state = { __noReply: true }
    await harness.advance(1000)
    assert.equal(reads().length, n + 1)
    const retry = reads().at(-1)
    state = makeGatewayState()
    if (by === 'read') await wake()
    else await sendNativeEvent(harness, 'event.state', state)
    await harness.native.say({ jsonrpc: '2.0', id: retry.id, result: makeGatewayState({ running: false }) })
    await flushMicrotasks()
    assert.equal(harness.badges.has('gateway-home'), false, by)
    await harness.advance(1000)
    assert.equal(reads().length, n + (by === 'read' ? 2 : 1))
  }
  assert.equal(syncs(), 2, 'only the deferred settings change and the native event sync')
  state = makeGatewayState({ running: false })
  await wake()
  const n = reads().length
  await harness.native.exit({ outcome: 'ended' })
  await harness.advance(5000)
  assert.equal(reads().length, n, 'no restart after exit')
})

test('a newer page snapshot supersedes a late retry and gets one host-owned follow-up if stopped', async () => {
  let state = makeGatewayState()
  const harness = await load({ nativeSend: createFakeGateway({ 'gateway.status': () => state }) })
  state = makeGatewayState({ running: false })
  await harness.emit('background.wake', {})
  state = { __noReply: true }
  await harness.advance(1000)
  const retry = harness.native.sent.at(-1)
  await pageCall(harness, { method: 'gateway.status', reqId: 'panel-read' })
  const page = harness.native.sent.at(-1)
  assert.notEqual(retry.id, page.id)
  await harness.native.say({ jsonrpc: '2.0', id: page.id, result: makeGatewayState({ running: false }) })
  await flushMicrotasks()
  await harness.native.say({ jsonrpc: '2.0', id: retry.id, result: makeGatewayState() })
  await flushMicrotasks()
  assert.equal(harness.badges.get('gateway-home'), true, 'the late retry cannot clear the badge')
  const sent = harness.native.sent.length
  state = makeGatewayState({ running: false })
  await harness.advance(5000)
  assert.equal(harness.native.sent.length, sent + 1, 'one follow-up even if that panel disappears')
  assert.equal(harness.native.sent.at(-1).method, 'gateway.status')
  assert.equal(harness.badges.get('gateway-home'), true)
})

test('a disappearing panel cannot strand a host recheck, and recovery sources coalesce', async () => {
  for (const via of ['panel-only', 'wake-and-panel', 'fresh-read', 'event', 'closed-during-recheck']) {
    let state = makeGatewayState()
    const harness = await load({
      settings: { gatewayOrigin: state.baseUrl, autoSyncProvider: true }, secrets: { loopbackKey: TEST_LOOPBACK_KEY },
      nativeSend: createFakeGateway({ 'gateway.status': () => state }),
    })
    const count = method => harness.native.sent.filter(m => m.method === method).length
    state = makeGatewayState({ running: false })
    if (via !== 'panel-only') await harness.emit('background.wake', {})
    const panel = await pageCall(harness, { method: 'gateway.status', frame: 'leaving' })
    assert.equal(panel.message.result.hostRecheck, true)
    assert.equal(panel.message.result.running, false)
    await harness.emit('settings.changed', { key: 'gatewayOrigin' })
    const reads = count('gateway.status')
    await harness.advance(300)
    state = makeGatewayState()
    if (via === 'fresh-read') await pageCall(harness, { method: 'gateway.status', frame: 'other' })
    if (via === 'event') await sendNativeEvent(harness, 'event.state', state)
    if (via === 'closed-during-recheck') {
      const recovered = state
      state = { __noReply: true }
      await harness.advance(300)
      const retry = harness.native.sent.at(-1)
      assert.equal(retry.method, 'gateway.status')
      await pageCall(harness, { method: 'gateway.status', frame: 'closing', reqId: 'closing-status' })
      await harness.emit('ui.message', { frame: 'closing', message: { type: 'cancel', reqId: 'closing-status' } })
      await harness.native.say({ jsonrpc: '2.0', id: retry.id, result: recovered })
    }
    // No more traffic from the leaving panel, even after the watcher interval.
    await harness.advance(5000)
    assert.equal(count('gateway.status'), reads + (via === 'event' ? 0 : via === 'closed-during-recheck' ? 2 : 1), via)
    assert.equal(harness.badges.has('gateway-home'), false, via)
    assert.equal(count('bridge.exportInfo'), 1, via)
    assert.ok(harness.providers.has('kettu-gateway-anthropic'))
    assert.equal(postedEvents(harness).filter(p => p.message.event === 'state' && p.message.data.running).length, 1)
    if (via === 'fresh-read') {
      await sendNativeEvent(harness, 'event.state', makeGatewayState({ uptimeSec: state.uptimeSec + 1 }))
      assert.equal(count('bridge.exportInfo'), 1, 'a matching event must not repeat the recovery sync')
      await sendNativeEvent(harness, 'event.state', makeGatewayState({ modelCount: state.modelCount + 1 }))
      assert.equal(count('bridge.exportInfo'), 2, 'a changed snapshot still triggers sync')
    }
  }
})

test('settings sync ignores status reads dispatched before a listener outage', async () => {
  let hold = false, exports = 0
  const harness = await load({
    settings: { gatewayOrigin: 'http://127.0.0.1:18425', autoSyncProvider: false },
    secrets: { loopbackKey: TEST_LOOPBACK_KEY },
    nativeSend: createFakeGateway({
      'gateway.status': () => hold ? { __noReply: true } : makeGatewayState(),
      'bridge.exportInfo': () => {
        exports++
        return exports === 1 ? { __error: { code: -32001, message: 'offline', data: { listenerDown: true } } } : makeExportInfo()
      },
    }),
  })
  await sendNativeEvent(harness, 'event.state', makeGatewayState())
  hold = true
  const before = harness.native.sent.filter(m => m.method === 'gateway.status').length
  await pageCall(harness, { method: 'gateway.status', frame: 'leaving-panel' })
  const stale = harness.native.sent.filter(m => m.method === 'gateway.status').at(-1)
  assert(stale)
  harness.setSetting('autoSyncProvider', true)
  await harness.emit('settings.changed', { key: 'autoSyncProvider', value: true })
  await flushMicrotasks(100)
  assert.equal(exports, 1)
  // This reply sampled running before listenerDown, but arrives after the conflict.
  await harness.native.say({ jsonrpc: '2.0', id: stale.id, result: makeGatewayState() })
  await flushMicrotasks()
  assert.equal(harness.providers.size, 0)
  assert.equal(harness.native.sent.filter(m => m.method === 'gateway.status').length, before + 1)
  hold = false
  await harness.advance(1000)
  assert.equal(harness.native.sent.filter(m => m.method === 'gateway.status').length, before + 2, 'the stale read did not consume the retained host check')
  assert.equal(exports, 2, 'only the post-outage status read consumes recovery')
  assert.equal(harness.providers.size, 1)
  await harness.advance(5000)
  assert.equal(harness.native.sent.filter(m => m.method === 'gateway.status').length, before + 2)
  assert.equal(exports, 2)
})

test('settings sync recognizes only listener outages, retries once and uses the latest settings without a panel', async () => {
  for (const mode of ['recover', 'busy', 'still-down', 'repeat', 'disable', 'exit', 'late-disable', 'late-exit']) {
    let attempts = 0, running = true
    const harness = await load({
      settings: { gatewayOrigin: 'http://127.0.0.1:1', autoSyncProvider: true },
      nativeSend: createFakeGateway({
        'gateway.status': () => makeGatewayState({ running }),
        'bridge.exportInfo': () => {
          attempts++
          if (mode === 'busy') return { __error: { code: -32001, message: 'busy', data: { migrationReport: true } } }
          if (attempts === 1 || mode === 'repeat') return { __error: { code: -32001, message: 'offline', data: { listenerDown: true } } }
          return mode.startsWith('late-') ? { __noReply: true } : makeExportInfo()
        },
      }),
    })
    const reads = () => harness.native.sent.filter(m => m.method === 'gateway.status').length
    const before = reads()
    await harness.emit('settings.changed', { key: 'gatewayOrigin' })
    await flushMicrotasks()
    assert.equal(attempts, 1)
    assert.equal(harness.providers.size, 0)
    harness.setSetting('gatewayOrigin', makeGatewayState().baseUrl)
    harness.setSecret('loopbackKey', TEST_LOOPBACK_KEY)
    if (mode === 'still-down') running = false
    if (mode.startsWith('late-')) await harness.advance(1000)
    const held = harness.native.sent.at(-1)
    if (mode.endsWith('disable')) {
      harness.setSetting('autoSyncProvider', false)
      await harness.emit('settings.changed', { key: 'autoSyncProvider', value: false })
    }
    if (mode.endsWith('exit')) await harness.native.exit({ outcome: 'ended' })
    if (mode.startsWith('late-')) {
      assert.equal(held.method, 'bridge.exportInfo')
      assert.equal(attempts, 2)
      // The host may still deliver a frame queued before the process exited.
      await harness.emit('native.message', { message: { jsonrpc: '2.0', id: held.id, result: makeExportInfo() } })
    }
    await harness.advance(60000)
    const retried = mode === 'recover' || mode === 'repeat' || mode.startsWith('late-')
    assert.equal(attempts, retried ? 2 : 1, mode)
    assert.equal(reads() - before, ['busy', 'exit'].includes(mode) ? 0 : 1, mode)
    assert.equal(harness.providers.size, mode === 'recover' ? 1 : 0, mode)
    if (mode === 'still-down') {
      running = true
      await harness.emit('background.wake', {})
      await flushMicrotasks()
      assert.equal(attempts, 2)
      assert.equal(harness.providers.size, 1)
    }
  }
})

test('older status replies cannot overwrite another panel or a newer native event', async () => {
  let hold = false
  const harness = await load({ settings: { autoSyncProvider: false }, nativeSend: createFakeGateway({
    'gateway.status': () => hold ? { __noReply: true } : makeGatewayState(),
  }) })
  hold = true
  const read = async frame => {
    await pageCall(harness, { frame, reqId: frame, method: 'gateway.status' })
    return harness.native.sent.at(-1).id
  }
  const answer = async (id, running) => {
    await harness.native.say({ jsonrpc: '2.0', id, result: makeGatewayState({ running }) })
    await flushMicrotasks()
  }
  const first = await read('first'), second = await read('second')
  await answer(second, true)
  await answer(first, false)
  assert.equal(harness.badges.has('gateway-home'), false)
  assert.equal(harness.posted.find(p => p.message.reqId === 'first').message.result.running, true)
  const retry = await read('retry')
  await sendNativeEvent(harness, 'event.state', makeGatewayState({ running: false }))
  await answer(retry, true)
  assert.equal(harness.badges.get('gateway-home'), true)
  assert.equal(harness.posted.find(p => p.message.reqId === 'retry').message.result.running, false)
})

test('migration report conflicts keep their specific marker across the host bridge', async () => {
  const harness = await load({ nativeSend: createFakeGateway({
    'bridge.migration': () => ({ __error: { code: -32001, message: 'conflict', data: { migrationReport: true } } }),
  }) })
  const { message } = await pageCall(harness, { type: 'bridge', method: 'migration', params: { force: false } })
  assert.equal(message.ok, false)
  assert.equal(message.error.code, -32001)
  assert.equal(message.error.data.migrationReport, true)
})

test('bridge migration maps the native report into the page answer', async () => {
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'bridge.migration': () => ({
        report: { ok: true, migrated: true, counts: { upstreamsMigrated: 2 }, items: [] },
      }),
    }),
  })
  const reply = await pageCall(harness, { type: 'bridge', method: 'migration', params: {} })
  assert.equal(reply.message.type, 'bridge.result')
  assert.equal(reply.message.ok, true)
  assert.deepEqual(reply.message.result.values, {})
  assert.equal(reply.message.result.migrated, true)
  assert.equal(reply.message.result.ok, true)
  assert.equal(reply.message.result.report.counts.upstreamsMigrated, 2)
})

test('bridge loopbackKey forwards bridge.loopbackKey and falls back to exportInfo when unimplemented', async () => {
  const harness = await load({ locale: 'en', nativeSend: createFakeGateway() })
  // Default fake rejects bridge.loopbackKey with -32601 -> fallback to bridge.exportInfo
  const fallback = await pageCall(harness, { type: 'bridge', method: 'loopbackKey', params: {} })
  assert.equal(fallback.message.type, 'bridge.result')
  assert.equal(fallback.message.ok, true)
  assert.equal(fallback.message.result.key, TEST_LOOPBACK_KEY)
  assert.equal(fallback.message.result.loopbackKey, TEST_LOOPBACK_KEY)

  const direct = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'bridge.loopbackKey': () => ({ key: TEST_LOOPBACK_KEY }),
    }),
  })
  const reply = await pageCall(direct, { type: 'bridge', method: 'loopbackKey', params: {} })
  assert.equal(reply.message.ok, true)
  assert.equal(reply.message.result.key, TEST_LOOPBACK_KEY)
  assert.equal(reply.message.result.loopbackKey, TEST_LOOPBACK_KEY)
})

test('bridge icon maps builtin names through in-process http.request and URLs through native bridge.icon', async () => {
  const httpPaths = []
  const nativeIconUrls = []
  const svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M0 0h24v24H0z"/></svg>'
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.request': (params) => {
        httpPaths.push(params)
        if (params.path === '/icons/openai.svg') {
          return { status: 200, headers: { 'content-type': 'image/svg+xml' }, body: svg }
        }
        if (params.path === '/api/icons/abcdef0123456789.svg') {
          return { status: 200, headers: { 'content-type': 'image/svg+xml' }, body: '<svg/>' }
        }
        if (params.path === '/icons/claude-color.png') {
          return { status: 200, headers: { 'content-type': 'image/png' }, body: '\u0089PNG\ufffd\ufffd' }
        }
        if (params.path === '/icons/missing.svg') {
          return { status: 404, headers: {}, body: 'not found' }
        }
        return { status: 404, headers: {}, body: '' }
      },
      'bridge.icon': (params) => {
        nativeIconUrls.push(params)
        return { ok: true, dataUrl: 'data:image/png;base64,AAAA', sourceUrl: 'https://example.com/favicon.ico' }
      },
    }),
  })

  const builtin = await pageCall(harness, {
    type: 'bridge',
    method: 'icon',
    params: { name: 'openai.svg' },
    frame: 'frame-icon',
  })
  assert.equal(builtin.message.type, 'bridge.result')
  assert.equal(builtin.message.ok, true)
  assert.equal(builtin.message.result.ok, true)
  assert.equal(builtin.message.result.sourceUrl, '/icons/openai.svg')
  assert.ok(builtin.message.result.dataUrl.startsWith('data:image/svg+xml;base64,'))
  assert.equal(
    Buffer.from(builtin.message.result.dataUrl.split(',')[1], 'base64').toString('utf8'),
    svg,
  )
  assert.equal(builtin.message.result.url, builtin.message.result.dataUrl)
  assert.deepEqual(httpPaths[0], { method: 'GET', path: '/icons/openai.svg' })

  // Masked variant reuses the same cache and does not refetch.
  const mask = await pageCall(harness, {
    type: 'bridge',
    method: 'icon',
    params: { name: 'openai.svg', mask: true },
  })
  assert.equal(mask.message.ok, true)
  assert.equal(mask.message.result.ok, true)
  assert.equal(httpPaths.length, 1, 'icon cache should avoid a second http.request')

  const stored = await pageCall(harness, {
    type: 'bridge',
    method: 'icon',
    params: { name: 'api/icons/abcdef0123456789.svg' },
  })
  assert.equal(stored.message.ok, true)
  assert.ok(stored.message.result.dataUrl.startsWith('data:image/svg+xml;base64,'))
  assert.deepEqual(httpPaths[1], { method: 'GET', path: '/api/icons/abcdef0123456789.svg' })

  const binary = await pageCall(harness, {
    type: 'bridge',
    method: 'icon',
    params: { name: 'claude-color.png' },
  })
  assert.equal(binary.message.ok, true)
  assert.equal(binary.message.result.ok, false)
  assert.match(binary.message.result.detail, /binary icon/i)

  const missing = await pageCall(harness, {
    type: 'bridge',
    method: 'icon',
    params: { name: 'missing.svg' },
  })
  assert.equal(missing.message.ok, true)
  assert.equal(missing.message.result.ok, false)
  assert.match(missing.message.result.detail, /404/)

  const remote = await pageCall(harness, {
    type: 'bridge',
    method: 'icon',
    params: { name: 'https://example.com', mask: true },
  })
  assert.equal(remote.message.ok, true)
  assert.equal(remote.message.result.dataUrl, 'data:image/png;base64,AAAA')
  assert.equal(remote.message.result.url, 'data:image/png;base64,AAAA')
  assert.deepEqual(nativeIconUrls[0], { url: 'https://example.com', mask: true })

  const dataUrl = await pageCall(harness, {
    method: 'bridge.icon',
    params: { url: 'data:image/svg+xml;base64,PHN2Zy8+' },
  })
  assert.equal(dataUrl.message.ok, true)
  assert.deepEqual(nativeIconUrls[1], { url: 'data:image/svg+xml;base64,PHN2Zy8+' })

  const invalid = await pageCall(harness, {
    type: 'bridge',
    method: 'icon',
    params: { name: '../secret.svg' },
  })
  assert.equal(invalid.message.ok, false)
  assert.equal(invalid.message.error.code, -32602)

  const urlInvalid = await pageCall(harness, {
    type: 'bridge',
    method: 'icon',
    params: { url: 'ftp://example.com/icon' },
  })
  assert.equal(urlInvalid.message.ok, false)
  assert.equal(urlInvalid.message.error.code, -32602)
})

test('bridge icon reassembles a chunked SVG response from http.request', async () => {
  const svg = '<svg xmlns="http://www.w3.org/2000/svg">' + '<g/>'.repeat(500) + '</svg>'
  const { raw, pieces } = chunkedFixture(svg, 128)
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.request': (params) => {
        assert.equal(params.path, '/icons/big.svg')
        return { chunked: true, transfer: 'icon-t', bytes: raw.length, chunks: pieces.length }
      },
      'http.chunk': (params) => ({
        transfer: 'icon-t',
        seq: params.seq,
        data: pieces[params.seq].toString('base64'),
        last: params.seq === pieces.length - 1,
        chunks: pieces.length,
        bytes: raw.length,
      }),
    }),
  })
  const reply = await pageCall(harness, {
    type: 'bridge',
    method: 'icon',
    params: { name: 'big.svg' },
  })
  assert.equal(reply.message.ok, true)
  assert.equal(reply.message.result.ok, true)
  assert.equal(
    Buffer.from(reply.message.result.dataUrl.split(',')[1], 'base64').toString('utf8'),
    svg,
  )
})

test('bridge icon decodes base64 binary icons and resolves all six import source names', async () => {
  const png = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x01, 0xff, 0xfe, 0x80])
  const svg = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M0 0h24v24H0z"/></svg>'
  const sources = [
    ['app-alma.png', 'image/png', png],
    ['antigravity-color.svg', 'image/svg+xml', Buffer.from(svg, 'utf8')],
    ['app-cc-switch.png', 'image/png', png],
    ['claudecode-color.svg', 'image/svg+xml', Buffer.from(svg, 'utf8')],
    ['codex-color.svg', 'image/svg+xml', Buffer.from(svg, 'utf8')],
    ['opencode.svg', 'image/svg+xml', Buffer.from(svg, 'utf8')],
  ]
  const httpPaths = []
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'http.request': (params) => {
        httpPaths.push(params.path)
        const hit = sources.find(([name]) => params.path === '/icons/' + name)
        if (!hit) return { status: 404, headers: {}, body: '' }
        const [, mime, raw] = hit
        if (mime === 'image/png') {
          return { status: 200, headers: { 'content-type': mime }, body: '', bodyBase64: raw.toString('base64') }
        }
        return { status: 200, headers: { 'content-type': mime }, body: raw.toString('utf8') }
      },
    }),
  })
  for (const [name, mime, raw] of sources) {
    const reply = await pageCall(harness, {
      type: 'bridge',
      method: 'icon',
      params: { name },
    })
    assert.equal(reply.message.ok, true, name)
    assert.equal(reply.message.result.ok, true, name)
    assert.equal(reply.message.result.sourceUrl, '/icons/' + name)
    assert.equal(reply.message.result.dataUrl, 'data:' + mime + ';base64,' + raw.toString('base64'), name)
    assert.equal(Buffer.from(reply.message.result.dataUrl.split(',')[1], 'base64').compare(raw), 0, name)
  }
  assert.deepEqual(httpPaths, sources.map(([name]) => '/icons/' + name))
})

test('kettu.importProvidersDraft excludes own plugin providers and maps others to drafts', async () => {
  const harness = await load({
    locale: 'en',
    providers: [
      {
        id: 'p000000000000-kettu-gateway-anthropic',
        name: 'Kettu Gateway',
        kind: 'plugin',
        presetId: null,
        isLocal: true,
        endpoints: { anthropic: 'http://127.0.0.1:18425' },
        models: ['group/main'],
      },
      {
        id: 'openai-main',
        name: 'OpenAI',
        kind: 'preset',
        presetId: 'openai',
        isLocal: false,
        endpoints: {
          chat: 'https://api.openai.com/v1',
          responses: 'https://api.openai.com/v1',
        },
        models: ['gpt-5.2'],
      },
    ],
    nativeSend: createFakeGateway(),
  })

  const reply = await pageCall(harness, { method: 'kettu.importProvidersDraft', frame: 'frame-import' })
  assert.equal(reply.message.ok, true)
  assert.equal(reply.message.result.drafts.length, 1)
  assert.deepEqual(reply.message.result.drafts[0], {
    name: 'OpenAI',
    presetId: 'openai',
    isLocal: false,
    protocols: {
      chat: 'https://api.openai.com/v1',
      responses: 'https://api.openai.com/v1',
    },
    models: ['gpt-5.2'],
    authType: 'api_key',
  })
})

test('kettu.openExternal opens https URLs and copies kettu:// import links with toast', async () => {
  const harness = await load({ locale: 'en', nativeSend: createFakeGateway() })

  const httpsReply = await pageCall(harness, {
    method: 'kettu.openExternal',
    params: { url: 'https://github.com/login/device', mode: 'open' },
  })
  assert.deepEqual(httpsReply.message.result, { opened: true, copied: false })
  assert.ok(harness.opened.some((o) => o.kind === 'url' && o.url === 'https://github.com/login/device'))

  const importUrl = 'kettu://provider/import?name=Router&data=xyz'
  const kettuReply = await pageCall(harness, {
    method: 'kettu.openExternal',
    params: { url: importUrl, mode: 'open' },
  })
  assert.deepEqual(kettuReply.message.result, {
    opened: false,
    copied: true,
    reason: 'scheme_not_openable',
  })
  assert.equal(harness.clipboard(), importUrl)
  assert.ok(harness.toasts.some((t) => /import/i.test(t.text)))

  const copyReply = await pageCall(harness, {
    type: 'bridge',
    method: 'openExternal',
    params: { url: 'http://127.0.0.1:18425', mode: 'copy' },
    frame: 'frame-copy',
  })
  assert.equal(copyReply.message.type, 'bridge.result')
  assert.deepEqual(copyReply.message.result, { opened: false, copied: true })
  assert.equal(harness.clipboard(), 'http://127.0.0.1:18425')

  const badScheme = await pageCall(harness, {
    method: 'kettu.openExternal',
    params: { url: 'javascript:alert(1)', mode: 'open' },
  })
  assert.equal(badScheme.message.ok, true)
  assert.equal(badScheme.message.result.reason, 'scheme_not_openable')
  assert.equal(harness.clipboard(), 'javascript:alert(1)')

  const missingUrl = await pageCall(harness, { method: 'kettu.openExternal', params: {} })
  assert.equal(missingUrl.message.ok, false)
  assert.equal(missingUrl.message.error.code, -32602)
  assert.equal(missingUrl.message.error.data.field, 'url')
})

test('declarative views, actions, status.set and ui.setBadge keep working', async () => {
  let currentState = makeGatewayState()
  const harness = await load({
    locale: 'zh-CN',
    settings: { gatewayOrigin: 'http://127.0.0.1:18425', autoSyncProvider: false },
    nativeSend: createFakeGateway({
      'gateway.status': () => currentState,
    }),
  })

  const pageData = await harness.hook('view.data', { view: 'status', params: {}, locale: 'zh-CN' })
  assert.equal(pageData.title, 'Kettu 网关')
  assert.ok(pageData.fields.some((f) => f.value === 'http://127.0.0.1:18425'))
  assert.ok(pageData.fields.some((f) => f.label === '网关版本' && f.value === '0.3.5'))
  assert.equal(pageData.actions, undefined)

  const fallbackData = await harness.hook('view.data', { view: 'status-fallback', params: {}, locale: 'en' })
  assert.equal(fallbackData.title, 'Kettu Gateway')
  assert.equal(fallbackData.actions, undefined)

  const manifest = JSON.parse(fs.readFileSync(path.join(pluginDir, 'plugin.json'), 'utf8'))
  const actionIds = manifest.extensions['sh.kettu'].actions.map((a) => a.id)
  assert.deepEqual(actionIds, ['open-console', 'sync-provider', 'copy-gateway-url'])

  const openRes = await harness.hook('action.run', { action: 'open-console', locale: 'en' })
  assert.deepEqual(openRes, { open: { view: 'console' } })

  const syncRes = await harness.hook('action.run', { action: 'sync-provider', locale: 'en' })
  assert.equal(typeof syncRes.notice, 'string')

  const copyRes = await harness.hook('action.run', { action: 'copy-gateway-url', locale: 'en' })
  assert.match(copyRes.notice, /127\.0\.0\.1:18425/)
  assert.equal(harness.clipboard(), 'http://127.0.0.1:18425')

  currentState = makeGatewayState({ lanEnabled: true, lanUrls: ['http://192.168.1.23:18425'] })
  await sendNativeEvent(harness, 'event.state', currentState)
  const lanData = await harness.hook('view.data', { view: 'status', params: {}, locale: 'en' })
  assert.ok(lanData.fields.some((f) => f.label === 'LAN Access' && f.value.includes('http://192.168.1.23:18425')))

  // Badge clears while running and dots on unexpected exit / background.wake
  assert.equal(harness.badges.has('gateway-home'), false)
  await harness.native.exit({ outcome: 'ended', exitCode: 1 })
  await flushMicrotasks()
  assert.equal(harness.badges.get('gateway-home'), true)
  await harness.emit('background.wake', {})
  await flushMicrotasks()
  assert.equal(harness.native.running, true)
  assert.equal(harness.badges.has('gateway-home'), false)
})

test('plugin storage is not required and sandbox remains QuickJS-compatible (no leaked host globals)', async () => {
  const harness = await load({ locale: 'en', nativeSend: createFakeGateway() })
  const bundle = fs.readFileSync(path.join(pluginDir, 'sh.kettu', 'main.js'), 'utf8')
  assert.ok(bundle.includes('http.chunk'))
  assert.ok(bundle.includes('bridge.exportInfo'))
  assert.ok(!bundle.includes('require("fs")'))
  assert.ok(harness.exports.FORWARDED_METHODS['http.request'])
  assert.equal(harness.exports.FORWARDED_METHODS['kettu.exportInfo'], 'bridge.exportInfo')
  assert.equal(harness.exports.FORWARDED_METHODS['bridge.exportInfo'], 'bridge.exportInfo')
  assert.equal(harness.exports.FORWARDED_METHODS['upstreams.list'], undefined)
})

// --- Tier 3 native host methods (0.3.0) ---

test('Tier 3: kettu.* native methods forward to bridge.* with alias names and object params', async () => {
  const seen = []
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({
      'bridge.chooseFolder': (params, message) => { seen.push(['bridge.chooseFolder', params.method || message.method]); return { path: 'C:/picked', canceled: false } },
      'bridge.saveDialog': (params) => { seen.push(['bridge.saveDialog', params.defaultName]); return { path: 'C:/out/usage.csv', canceled: false } },
      'bridge.openDialog': () => ({ path: 'C:/in/words.txt', canceled: false }),
      'bridge.saveFile': (params) => ({ ok: true, path: params.path, bytes: 5, overwritten: false }),
      'bridge.readFile': () => ({ ok: true, path: 'C:/in/words.txt', text: 'a\nb\n', bytes: 4 }),
      'bridge.openPath': () => ({ ok: true, path: 'C:/out', mode: 'reveal' }),
      'bridge.lan': () => ({
        hostname: 'pc', primary: '192.168.1.2', primaryUrl: 'http://192.168.1.2:18425', gatewayPort: 18425, lanEnabled: false,
        interfaces: [{ name: 'Ethernet', addresses: ['192.168.1.2'] }],
        addresses: [{ address: '192.168.1.2', url: 'http://192.168.1.2:18425', kind: 'local', interface: 'Ethernet' }],
      }),
      'bridge.capabilities': () => ({ tier: 3, platform: 'win32', folderPicker: true, saveDialog: true }),
    }),
  })
  const cases = [
    ['kettu.chooseFolder', { title: 't', defaultPath: 'd' }, 'C:/picked'],
    ['chooseFolder', { title: 't' }, 'C:/picked'],
    ['bridge.chooseFolder', { title: 't' }, 'C:/picked'],
    ['kettu.saveDialog', { defaultName: 'usage.csv' }, 'C:/out/usage.csv'],
    ['kettu.openDialog', { title: 'Open' }, 'C:/in/words.txt'],
  ]
  for (const [method, params, want] of cases) {
    const reply = await pageCall(harness, { method, params })
    assert.equal(reply.message.ok, true, method + ': ' + JSON.stringify(reply.message))
    assert.equal(reply.message.result.path, want, method)
  }
  for (const [method, params] of [
    ['kettu.saveFile', { path: 'C:/out/a.txt', text: 'hi' }],
    ['kettu.readFile', { path: 'C:/in/words.txt' }],
    ['kettu.openPath', { path: 'C:/out' }],
    ['kettu.lan', {}],
    ['kettu.capabilities', {}],
  ]) {
    const reply = await pageCall(harness, { method, params })
    assert.equal(reply.message.ok, true, method + ': ' + JSON.stringify(reply.message))
  }
  const caps = await pageCall(harness, { method: 'kettu.capabilities', params: {} })
  assert.equal(caps.message.result.tier, 3)
  const lan = await pageCall(harness, { method: 'kettu.lan', params: {} })
  assert.equal(lan.message.result.primary, '192.168.1.2')
  // Non-object params are refused before native.send.
  const bad = await pageCall(harness, { method: 'kettu.saveFile', params: 'not-an-object' })
  assert.equal(bad.message.ok, false)
  assert.equal(bad.message.error.code, -32602)
  // Messages reach native with the bridge.* method names.
  assert.ok(harness.native.sent.some((m) => m.method === 'bridge.chooseFolder'))
  assert.ok(harness.native.sent.some((m) => m.method === 'bridge.capabilities'))
})

test('Tier 3: native dialog timeout is 5 minutes + slack, not the 45 s control timeout', async () => {
  const harness = await load({
    locale: 'en',
    nativeSend: createFakeGateway({ 'bridge.chooseFolder': () => ({ __noReply: true }) }),
  })
  const emitPromise = harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-dlg',
    message: { type: 'rpc', reqId: 'p-dlg', method: 'kettu.chooseFolder', params: {} },
  })
  await flushMicrotasks()
  await harness.advance(60000)
  await flushMicrotasks()
  assert.equal(harness.posted.filter((p) => p.message?.reqId === 'p-dlg').length, 0, 'picker outlives the 45 s control timeout')
  await harness.advance(260000)
  await emitPromise
  await flushMicrotasks()
  const reply = harness.posted.find((p) => p.message?.reqId === 'p-dlg')
  assert.ok(reply)
  assert.equal(reply.message.ok, false)
  assert.equal(reply.message.error.code, -32000)
  assert.match(reply.message.error.message, /timeout/i)
})

test('Tier 3: an older gateway without native methods answers -32601 so the page falls back', async () => {
  // The default fake gateway has no bridge.chooseFolder etc.: -32601.
  const harness = await load({ locale: 'en', nativeSend: createFakeGateway() })
  for (const method of ['kettu.chooseFolder', 'kettu.saveDialog', 'kettu.lan', 'kettu.capabilities']) {
    const reply = await pageCall(harness, { method, params: {} })
    assert.equal(reply.message.ok, false)
    assert.equal(reply.message.error.code, -32601, method)
  }
})

test('Tier 3: native.send failure re-starts the program once and succeeds; a kept-down program answers -32000', async () => {
  // The program ended between Tier 2's start check and its send: Kettu's
  // native.send throws "The program does not run; start it with native.start"
  // before any native.exited reaches the script. Tier 2 forgets the running
  // flag, starts the program again and retries this call once.
  let capSends = 0
  const harness = await load({
    locale: 'en',
    nativeSend: async (message, native) => {
      if (message.method === 'bridge.capabilities') {
        capSends++
        if (capSends === 1) {
          // The program is gone, but the exit notice has not arrived here yet.
          native.running = false
          throw new Error('The program does not run; start it with native.start')
        }
      }
      await native.say({ jsonrpc: '2.0', id: message.id, result: message.method === 'bridge.capabilities' ? { tier: 3 } : { path: '', canceled: true } })
    },
  })
  const startsBefore = harness.native.starts
  const reply = await pageCall(harness, { method: 'kettu.capabilities', params: {}, reqId: 'p-restart' })
  assert.equal(reply.message.ok, true, JSON.stringify(reply.message))
  assert.equal(reply.message.result.tier, 3)
  assert.ok(harness.native.starts >= startsBefore + 1, 'program was started again for the retry')
  assert.equal(harness.native.running, true)
  assert.equal(capSends, 2, 'the failed send was retried exactly once')
})

test('Tier 3: a program Kettu keeps down makes native.start fail and the call answers -32000', async () => {
  let capSends = 0
  const harness = await load({
    locale: 'en',
    nativeStart: (native) => {
      // After the load start the program is kept down: any later start is refused.
      if (native.starts > 1) throw new Error("Kettu keeps the program down after three ends in a minute; start it on the plugin's page")
    },
    nativeSend: async (message, native) => {
      if (message.method === 'bridge.capabilities') {
        capSends++
        // The program ended by itself before the send: no exit event reached
        // this script, and native.start is now refused (kept down).
        native.running = false
        throw new Error('The program does not run; start it with native.start')
      }
      await native.say({ jsonrpc: '2.0', id: message.id, result: {} })
    },
  })
  const reply = await pageCall(harness, { method: 'kettu.capabilities', params: {}, reqId: 'p-down' })
  assert.equal(reply.message.ok, false)
  assert.equal(reply.message.error.code, -32000)
  assert.match(reply.message.error.message, /program|native|down|unavailable/i)
  assert.equal(capSends, 1, 'no further send after the refused restart')
})


test('late native reply cannot cross a reused page ID, and cancel is scoped to its frame', async () => {
  const harness = await load({ nativeSend: createFakeGateway({ 'http.request': () => ({ __noReply: true }) }) })
  const send = frame => pageCall(harness, { frame, reqId: 'repeat', method: 'http.request', params: { path: '/api/groups/draft' } })
  await send('a')
  const old = harness.native.sent.at(-1)
  await harness.advance(120001)
  await flushMicrotasks()
  assert.ok(harness.native.sent.some(m => m.method === 'cancel' && m.params.id === old.id))
  await send('a')
  const current = harness.native.sent.at(-1)
  await send('b')
  const other = harness.native.sent.at(-1)
  assert.equal(new Set([old.id, current.id, other.id]).size, 3)
  await harness.emit('ui.message', { frame: 'b', message: { type: 'cancel', reqId: 'repeat' } })
  await flushMicrotasks()
  assert.equal(harness.native.sent.at(-1).params.id, other.id)
  const start = harness.posted.length
  for (const req of [old, other, current]) await harness.native.say({ jsonrpc: '2.0', id: req.id, result: req.id })
  await flushMicrotasks()
  const replies = harness.posted.slice(start).filter(p => p.message.reqId === 'repeat')
  assert.equal(replies.length, 1)
  assert.equal(replies[0].frame, 'a')
  assert.equal(replies[0].message.result, current.id)
})

test('plugin folder browse survives the HTTP timeout; export uses its dedicated native route', async () => {
  const harness = await load({ nativeSend: createFakeGateway({
    'http.request': () => ({ __noReply: true }),
    'bridge.saveExport': () => ({ canceled: true }),
    'bridge.saveWords': () => ({ __noReply: true }),
  }) })
  await pageCall(harness, { reqId: 'browse', method: 'http.request', params: { path: '/api/plugins/choose', method: 'POST' } })
  const browse = harness.native.sent.at(-1)
  await harness.advance(300001)
  await flushMicrotasks()
  assert.ok(!harness.posted.some(p => p.message.reqId === 'browse'))
  await harness.native.say({ jsonrpc: '2.0', id: browse.id, result: { status: 200, body: '{}' } })
  await flushMicrotasks()
  assert.ok(harness.posted.some(p => p.message.reqId === 'browse' && p.message.ok))
  const result = await pageCall(harness, { method: 'kettu.saveExport', params: { route: '/api/archive/file' } })
  assert.equal(result.message.result.canceled, true)
  await pageCall(harness, { reqId: 'words', method: 'kettu.saveWords', params: { text: 'one\ntwo\n' } })
  const words = harness.native.sent.at(-1)
  assert.equal(words.method, 'bridge.saveWords')
  assert.equal(words.params.text, 'one\ntwo\n')
  await harness.advance(310001)
  await flushMicrotasks()
  assert.ok(!harness.posted.some(p => p.message.reqId === 'words'))
  await harness.advance(65000)
  await flushMicrotasks()
  assert.ok(harness.native.sent.some(m => m.method === 'cancel' && m.params.id === words.id))
})

test('manual sync cancellation reaches both native attempts and stops late side effects', async () => {
  const harness = await load({ nativeSend: createFakeGateway() })
  for (const phase of ['first', 'fallback', 'settings-copy', 'settings-register']) {
    const listeners = {}, sent = [], effects = []
    let release
    harness.exports.init({
      on(name, fn) { listeners[name] = fn },
      async call(name, value) {
        if (name === 'native.send') {
          sent.push(value)
          if (value.method === 'gateway.status') listeners['native.message']({ message: { id: value.id, result: makeGatewayState() } })
        }
        if (name === 'settings.secret') return new Promise(resolve => { release = resolve })
        if (name === 'settings.get' && value === 'gatewayOrigin') return makeExportInfo().provider.baseUrl
        if (['system.clipboard.write', 'providers.register', 'providers.update', 'ui.toast'].includes(name)) effects.push(name)
      },
    })
    await flushMicrotasks()
    const send = type => listeners['ui.message']({ frame: 'x', message: { type, reqId: 'sync', method: 'kettu.syncRegisteredProvider' } })
    send('rpc')
    await flushMicrotasks()
    assert.equal(sent.at(-1).method, 'bridge.exportInfo')
    if (phase === 'fallback') {
      listeners['native.message']({ message: { id: sent.at(-1).id, error: { code: -32601, message: 'unsupported' } } })
      await flushMicrotasks()
      assert.equal(sent.at(-1).method, 'kettu.exportInfo')
    }
    const id = sent.at(-1).id
    const reply = () => listeners['native.message']({ message: { id, result: makeExportInfo() } })
    if (phase.startsWith('settings')) {
      reply()
      await flushMicrotasks()
      send('cancel')
      release(phase === 'settings-copy' ? '' : TEST_LOOPBACK_KEY)
    } else {
      send('cancel')
      await flushMicrotasks()
      assert.ok(sent.some(m => m.method === 'cancel' && m.params.id === id))
      reply()
    }
    await flushMicrotasks()
    assert.deepEqual(effects, [], phase)
  }
})

test('settings changes retry only completed, uncanceled protocol setup', async () => {
  const harness = await load({ nativeSend: createFakeGateway() })
  for (const phase of ['clipboard', 'denied', 'toast', 'registration']) {
    const listeners = {}, registrations = []
    let release, protocol, ready = phase === 'registration'
    harness.exports.init({
      on(name, fn) { listeners[name] = fn },
      async call(name, value) {
        if (name === 'native.send') {
          const result = value.method === 'gateway.status' ? makeGatewayState() : makeExportInfo(value.params.protocol)
          listeners['native.message']({ message: { id: value.id, result } })
        }
        if (name === 'settings.secret') return ready ? TEST_LOOPBACK_KEY : ''
        if (name === 'settings.get') return value === 'gatewayOrigin' ? makeExportInfo().provider.baseUrl : true
        if (name === 'providers.register' || name === 'providers.update') registrations.push(value.protocol)
        if (protocol !== 'chat') return
        if (phase === 'denied' && name === 'system.clipboard.write') throw new Error('denied')
        if (name === ({ clipboard: 'system.clipboard.write', toast: 'ui.toast', registration: 'providers.register' })[phase]) {
          return new Promise(resolve => { release = resolve })
        }
      },
    })
    await flushMicrotasks()
    const sync = async p => {
      protocol = p
      listeners['ui.message']({ frame: 'sync', message: { type: 'rpc', method: 'kettu.syncRegisteredProvider', reqId: p, params: { protocol: p } } })
      await flushMicrotasks()
    }
    await sync('chat')
    if (phase !== 'denied') {
      assert.equal(typeof release, 'function', phase)
      listeners['ui.message']({ frame: 'sync', message: { type: 'cancel', reqId: 'chat' } })
      release()
      await flushMicrotasks()
    }
    ready = false
    await sync('gemini')
    registrations.length = 0
    ready = true
    listeners['settings.changed']({ key: 'loopbackKey', secret: true })
    await flushMicrotasks(80)
    assert.deepEqual(registrations, ['gemini'], phase)
  }
})

test('clipboard denial never claims a copied key or exposes it in a toast', async () => {
  const harness = await load({ nativeSend: createFakeGateway() })
  const listeners = {}, notices = []
  let result
  harness.exports.init({
    on(name, fn) { listeners[name] = fn },
    async call(name, value) {
      if (name === 'native.send') listeners['native.message']({ message: { id: value.id, result: value.method === 'gateway.status' ? makeGatewayState() : makeExportInfo('chat') } })
      if (name === 'system.clipboard.write') throw new Error('denied')
      if (name === 'ui.toast') notices.push(value)
      if (name === 'ui.postMessage') result = value.result
    },
  })
  await flushMicrotasks()
  listeners['ui.message']({ frame: 'x', message: { type: 'rpc', reqId: 'clip', method: 'kettu.syncRegisteredProvider', params: { protocol: 'chat' } } })
  await flushMicrotasks()
  assert.equal(result.copiedKey, false)
  assert.equal(result.synced, false)
  assert.match(notices.join(''), /could not copy|未能复制/i)
  assert.ok(!JSON.stringify([notices, result]).includes(TEST_LOOPBACK_KEY))
})

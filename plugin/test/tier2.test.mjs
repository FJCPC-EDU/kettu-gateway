import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import vm from 'node:vm'
import { fileURLToPath } from 'node:url'
import { loadPlugin } from '@kettuai/plugin-api/testing'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const pluginDir = path.resolve(__dirname, '..')
// Assembled at runtime so marketplace secret scanners don't flag this fake test key.
const TEST_LOOPBACK_KEY = ['sk', 'kgw', 'fixturekey0123456789abcdef012345'].join('-')

function makeGatewayStatus(overrides = {}) {
  return {
    running: true,
    version: '0.1.0',
    startedAt: 1766500000000,
    port: 18425,
    lanEnabled: false,
    listenHost: '127.0.0.1',
    lanAddresses: ['192.168.1.23'],
    baseUrl: 'http://127.0.0.1:18425',
    corsOrigins: [],
    activeRequests: 0,
    uptimeSec: 12,
    modelCount: 2,
    models: ['group/main', 'openai/gpt-5.2'],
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

async function flushMicrotasks(rounds = 20) {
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
      await native.say({ jsonrpc: '2.0', id: message.id, result: makeGatewayStatus() })
      return
    }
    if (message.method === 'kettu.exportInfo') {
      const proto = message.params?.protocol || 'anthropic'
      await native.say({ jsonrpc: '2.0', id: message.id, result: makeExportInfo(proto) })
      return
    }
    await native.say({
      jsonrpc: '2.0',
      id: message.id,
      error: { code: -32601, message: `Method not found: ${message.method}` },
    })
  }
}

test('manifest and icon meet Kettu plugin constraints', () => {
  const manifest = JSON.parse(fs.readFileSync(path.join(pluginDir, 'plugin.json'), 'utf8'))
  const pkg = JSON.parse(fs.readFileSync(path.join(pluginDir, 'package.json'), 'utf8'))
  assert.equal(manifest.version, '0.2.0')
  assert.equal(pkg.version, '0.2.0')
  const ext = manifest.extensions['sh.kettu']
  assert.equal(ext.format, 1)
  assert.equal(ext.api, 1)
  assert.equal(ext.script, './sh.kettu/main.js')

  const bundleSize = fs.statSync(path.join(pluginDir, 'sh.kettu', 'main.js')).size
  assert.ok(bundleSize > 0 && bundleSize <= 256 * 1024, `bundle size ${bundleSize} must be <= 256 KiB`)

  const iconBuf = fs.readFileSync(path.join(pluginDir, 'assets', 'icon.png'))
  assert.ok(iconBuf.length <= 512 * 1024, 'icon must be <= 512 KB')
  // PNG magic + IHDR width/height = 256x256
  assert.deepEqual([...iconBuf.subarray(0, 8)], [137, 80, 78, 71, 13, 10, 26, 10])
  assert.equal(iconBuf.readUInt32BE(16), 256)
  assert.equal(iconBuf.readUInt32BE(20), 256)

  // Verify sidebar.page slot points to console with a valid monochrome SVG icon <= 32 KB
  assert.ok(Array.isArray(ext.slots), 'slots must be declared')
  const sidebarSlot = ext.slots.find((s) => s.id === 'gateway-home')
  assert.ok(sidebarSlot, 'gateway-home sidebar.page slot must exist')
  assert.equal(sidebarSlot.slot, 'sidebar.page')
  assert.equal(sidebarSlot.view, 'console')
  assert.equal(sidebarSlot.icon, './sh.kettu/sidebar-icon.svg')
  assert.equal(sidebarSlot.title?.en, 'Kettu Gateway')
  assert.equal(sidebarSlot.title?.['zh-CN'], 'Kettu 网关')

  const svgPath = path.resolve(pluginDir, sidebarSlot.icon)
  const svgBuf = fs.readFileSync(svgPath)
  assert.ok(svgBuf.length > 0 && svgBuf.length <= 32 * 1024, `sidebar svg size ${svgBuf.length} must be <= 32 KB`)
  const svgText = svgBuf.toString('utf8')
  assert.ok(svgText.includes('<svg ') && svgText.includes('viewBox="0 0 24 24"'), 'sidebar svg must have 24x24 viewBox')
  assert.ok(svgText.includes('currentColor'), 'sidebar svg must use currentColor')
  assert.ok(!svgText.toLowerCase().includes('<script'), 'sidebar svg must not contain <script>')
  assert.ok(!['<lineargradient', '<radialgradient', '<image', '<foreignobject'].some((tag) => svgText.toLowerCase().includes(tag)), 'sidebar svg must stay monochrome plain shapes')
  const svgWithoutXmlns = svgText.replace('http://www.w3.org/2000/svg', '')
  assert.ok(!svgWithoutXmlns.includes('http://') && !svgWithoutXmlns.includes('https://'), 'sidebar svg must not reference external URLs')

  // Verify fallback view does not set pane or page
  const consoleView = ext.views.find((v) => v.id === 'console')
  assert.equal(consoleView.kind, 'custom')
  assert.equal(consoleView.entry, './sh.kettu/ui/index.html')
  assert.equal(consoleView.pane, true)
  assert.equal(consoleView.page, undefined)
  const fallbackView = ext.views.find((v) => v.id === consoleView.fallback)
  assert.ok(fallbackView, 'fallback view must exist')
  assert.notEqual(fallbackView.kind, 'custom')
  assert.equal(fallbackView.page, undefined)
  assert.equal(fallbackView.pane, undefined)

  // Verify native.programs only declares compliant targets (no bare darwin binary)
  assert.ok(Array.isArray(ext.native?.programs) && ext.native.programs.length >= 1)
  assert.deepEqual(ext.native.programs, [
    {
      platform: 'win32',
      arch: 'x64',
      path: './sh.kettu/bin/kettu-gateway-win32-x64.exe',
    },
  ])
  for (const prog of ext.native.programs) {
    if (prog.platform === 'darwin') {
      assert.ok(prog.run && prog.run.endsWith('.app'), 'darwin program must bundle an .app archive with run')
    }
  }
})

test('bootstraps native gateway, updates status line, and forwards RPC requests via ui.message', async () => {
  const harness = loadPlugin(pluginDir, {
    locale: 'en',
    nativeSend: createFakeGateway({
      'groups.list': () => ({ groups: [{ id: 'main', name: 'Main' }], states: {} }),
    }),
  })
  await flushMicrotasks()

  assert.equal(harness.native.running, true)
  assert.ok(harness.statuses.some((s) => typeof s === 'string' && s.includes(':18425')))

  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-1',
    message: { type: 'rpc', reqId: 'p-1', method: 'groups.list', params: {} },
  })
  await flushMicrotasks()

  const reply = harness.posted.find((p) => p.frame === 'frame-1' && p.message?.reqId === 'p-1')
  assert.ok(reply, 'should reply to originating frame')
  assert.equal(reply.message.type, 'rpc.result')
  assert.equal(reply.message.ok, true)
  assert.deepEqual(reply.message.result.groups, [{ id: 'main', name: 'Main' }])
})

test('unknown RPC method returns JSON-RPC -32601 error result to UI frame', async () => {
  const harness = loadPlugin(pluginDir, {
    locale: 'zh-CN',
    nativeSend: createFakeGateway(),
  })
  await flushMicrotasks()

  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'zh-CN',
    frame: 'frame-err',
    message: { type: 'rpc', reqId: 'p-bad', method: 'nonexistent.method' },
  })
  await flushMicrotasks()

  const reply = harness.posted.find((p) => p.frame === 'frame-err' && p.message?.reqId === 'p-bad')
  assert.ok(reply)
  assert.equal(reply.message.ok, false)
  assert.equal(reply.message.error.code, -32601)
})

test('RPC timeout rejects pending request and clears timer', async () => {
  const harness = loadPlugin(pluginDir, {
    locale: 'en',
    nativeSend: createFakeGateway({
      'upstreams.test': () => ({ __noReply: true }),
    }),
  })
  await flushMicrotasks()

  const emitPromise = harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-timeout',
    message: { type: 'rpc', reqId: 'p-to', method: 'upstreams.test', params: { id: 'openai' } },
  })
  await flushMicrotasks()
  await harness.advance(31000)
  await emitPromise
  await flushMicrotasks()

  const reply = harness.posted.find((p) => p.frame === 'frame-timeout' && p.message?.reqId === 'p-to')
  assert.ok(reply)
  assert.equal(reply.message.ok, false)
  assert.equal(reply.message.error.code, -32000)
  assert.match(reply.message.error.message, /timeout/i)
})

test('native.exited rejects pending RPCs, updates status to Stopped, broadcasts state, and refreshes views', async () => {
  const harness = loadPlugin(pluginDir, {
    locale: 'en',
    nativeSend: createFakeGateway({
      'logs.recent': () => ({ __noReply: true }),
    }),
  })
  await flushMicrotasks()

  const emitPromise = harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-exit',
    message: { type: 'rpc', reqId: 'p-exit', method: 'logs.recent', params: { limit: 50 } },
  })
  await flushMicrotasks()

  await harness.native.exit({ outcome: 'ended', exitCode: 1 })
  await emitPromise
  await flushMicrotasks()

  const rpcReply = harness.posted.find((p) => p.frame === 'frame-exit' && p.message?.reqId === 'p-exit')
  assert.ok(rpcReply)
  assert.equal(rpcReply.message.ok, false)
  assert.match(rpcReply.message.error.message, /exited/i)

  const stateEvent = harness.posted.find(
    (p) => p.view === 'console' && p.message?.type === 'event' && p.message?.event === 'gateway.state',
  )
  assert.ok(stateEvent)
  assert.equal(stateEvent.message.data.running, false)
  assert.equal(harness.statuses.at(-1), 'Stopped')
  assert.ok(harness.refreshes.length >= 1)
})

test('forwards gateway push events and auto-syncs provider when settings are ready', async () => {
  const loopbackKey = TEST_LOOPBACK_KEY
  const harness = loadPlugin(pluginDir, {
    locale: 'en',
    settings: {
      gatewayOrigin: 'http://127.0.0.1:18425',
      autoSyncProvider: true,
    },
    secrets: {
      loopbackKey,
    },
    nativeSend: createFakeGateway(),
  })
  await flushMicrotasks()

  await harness.native.say({
    jsonrpc: '2.0',
    method: 'event.gateway.state',
    params: makeGatewayStatus({ modelCount: 3, models: ['group/main', 'openai/gpt-5.2', 'auto/claude'] }),
  })
  await flushMicrotasks(16)

  const pushedState = harness.posted.find(
    (p) => p.view === 'console' && p.message?.type === 'event' && p.message?.event === 'gateway.state',
  )
  assert.ok(pushedState)
  assert.equal(pushedState.message.data.modelCount, 3)
  assert.ok(harness.providers.has('kettu-gateway-anthropic'), 'autoSync should register anthropic provider')

  await harness.native.say({
    jsonrpc: '2.0',
    method: 'event.log.entry',
    params: { id: 'l-1', level: 'info', kind: 'route', model: 'group/main' },
  })
  await harness.native.say({
    jsonrpc: '2.0',
    method: 'event.oauth.completed',
    params: { flowId: 'f-1', upstreamId: 'codex', state: 'completed' },
  })
  await flushMicrotasks()

  assert.ok(harness.posted.some((p) => p.message?.event === 'log.entry' && p.message?.data?.id === 'l-1'))
  assert.ok(harness.posted.some((p) => p.message?.event === 'oauth.completed' && p.message?.data?.flowId === 'f-1'))
})

test('kettu.importProvidersDraft excludes own plugin providers and maps others to drafts', async () => {
  const harness = loadPlugin(pluginDir, {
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
  await flushMicrotasks()

  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-import',
    message: { type: 'rpc', reqId: 'p-imp', method: 'kettu.importProvidersDraft' },
  })
  await flushMicrotasks()

  const reply = harness.posted.find((p) => p.frame === 'frame-import' && p.message?.reqId === 'p-imp')
  assert.ok(reply)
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

test('kettu.syncRegisteredProvider guides missing loopbackKey, then registers and updates once configured', async () => {
  const loopbackKey = TEST_LOOPBACK_KEY
  const harness = loadPlugin(pluginDir, {
    locale: 'zh-CN',
    settings: {
      gatewayOrigin: 'http://127.0.0.1:18425',
      autoSyncProvider: false,
    },
    secrets: {},
    nativeSend: createFakeGateway(),
  })
  await flushMicrotasks()

  // 1. Missing secret -> copies loopbackKey & shows toast
  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'zh-CN',
    frame: 'frame-sync',
    message: { type: 'rpc', reqId: 'p-sync-1', method: 'kettu.syncRegisteredProvider', params: { protocol: 'chat' } },
  })
  await flushMicrotasks(12)

  const reply1 = harness.posted.find((p) => p.frame === 'frame-sync' && p.message?.reqId === 'p-sync-1')
  assert.equal(reply1.message.ok, true)
  assert.equal(reply1.message.result.synced, false)
  assert.equal(reply1.message.result.needsLoopbackKey, true)
  assert.equal(harness.clipboard(), loopbackKey)
  assert.ok(harness.toasts.length >= 1)

  // 2. Set secret -> sync registers provider
  harness.setSecret('loopbackKey', loopbackKey)
  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'zh-CN',
    frame: 'frame-sync',
    message: { type: 'rpc', reqId: 'p-sync-2', method: 'kettu.syncRegisteredProvider', params: { protocol: 'chat' } },
  })
  await flushMicrotasks(12)

  const reply2 = harness.posted.find((p) => p.frame === 'frame-sync' && p.message?.reqId === 'p-sync-2')
  assert.equal(reply2.message.ok, true)
  assert.equal(reply2.message.result.synced, true)
  assert.equal(reply2.message.result.updated, false)
  assert.ok(harness.providers.has('kettu-gateway-chat'))

  // 3. Second sync calls providers.update
  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'zh-CN',
    frame: 'frame-sync',
    message: { type: 'rpc', reqId: 'p-sync-3', method: 'kettu.syncRegisteredProvider', params: { protocol: 'chat' } },
  })
  await flushMicrotasks(12)

  const reply3 = harness.posted.find((p) => p.frame === 'frame-sync' && p.message?.reqId === 'p-sync-3')
  assert.equal(reply3.message.ok, true)
  assert.equal(reply3.message.result.synced, true)
  assert.equal(reply3.message.result.updated, true)
})

test('kettu.syncRegisteredProvider detects mismatched gatewayOrigin', async () => {
  const harness = loadPlugin(pluginDir, {
    locale: 'en',
    settings: {
      gatewayOrigin: 'http://127.0.0.1:19999',
      autoSyncProvider: false,
    },
    secrets: {
      loopbackKey: TEST_LOOPBACK_KEY,
    },
    nativeSend: createFakeGateway(),
  })
  await flushMicrotasks()

  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-origin',
    message: { type: 'rpc', reqId: 'p-origin', method: 'kettu.syncRegisteredProvider' },
  })
  await flushMicrotasks(12)

  const reply = harness.posted.find((p) => p.frame === 'frame-origin' && p.message?.reqId === 'p-origin')
  assert.equal(reply.message.ok, true)
  assert.equal(reply.message.result.synced, false)
  assert.equal(reply.message.result.needsGatewayOrigin, true)
  assert.equal(reply.message.result.expectedOrigin, 'http://127.0.0.1:18425')
})

test('kettu.openExternal opens https URLs and copies kettu:// import links with toast', async () => {
  const harness = loadPlugin(pluginDir, {
    locale: 'en',
    nativeSend: createFakeGateway(),
  })
  await flushMicrotasks()

  // https open
  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-ext',
    message: {
      type: 'rpc',
      reqId: 'p-https',
      method: 'kettu.openExternal',
      params: { url: 'https://github.com/login/device', mode: 'open' },
    },
  })
  await flushMicrotasks()

  const httpsReply = harness.posted.find((p) => p.frame === 'frame-ext' && p.message?.reqId === 'p-https')
  assert.deepEqual(httpsReply.message.result, { opened: true, copied: false })
  assert.ok(harness.opened.some((o) => o.kind === 'url' && o.url === 'https://github.com/login/device'))

  // kettu:// open -> falls back to clipboard + toast + scheme_not_openable
  const importUrl = 'kettu://provider/import?name=Router&data=xyz'
  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-ext',
    message: {
      type: 'rpc',
      reqId: 'p-kettu',
      method: 'kettu.openExternal',
      params: { url: importUrl, mode: 'open' },
    },
  })
  await flushMicrotasks()

  const kettuReply = harness.posted.find((p) => p.frame === 'frame-ext' && p.message?.reqId === 'p-kettu')
  assert.deepEqual(kettuReply.message.result, {
    opened: false,
    copied: true,
    reason: 'scheme_not_openable',
  })
  assert.equal(harness.clipboard(), importUrl)

  // copy mode
  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-ext',
    message: {
      type: 'rpc',
      reqId: 'p-copy',
      method: 'kettu.openExternal',
      params: { url: 'http://127.0.0.1:18425', mode: 'copy' },
    },
  })
  await flushMicrotasks()

  const copyReply = harness.posted.find((p) => p.frame === 'frame-ext' && p.message?.reqId === 'p-copy')
  assert.deepEqual(copyReply.message.result, { opened: false, copied: true })
  assert.equal(harness.clipboard(), 'http://127.0.0.1:18425')
})

test('settings.changed forwards host.settings event for loopbackKey', async () => {
  const harness = loadPlugin(pluginDir, {
    locale: 'en',
    settings: { autoSyncProvider: false },
    nativeSend: createFakeGateway(),
  })
  await flushMicrotasks()

  await harness.emit('settings.changed', { key: 'loopbackKey', secret: true, value: null })
  await flushMicrotasks()

  const ev = harness.posted.find(
    (p) => p.view === 'console' && p.message?.type === 'event' && p.message?.event === 'host.settings',
  )
  assert.ok(ev)
  assert.deepEqual(ev.message.data, { key: 'loopbackKey', secret: true, value: null })
})

test('declarative views (status & status-fallback) and search actions work cleanly', async () => {
  const harness = loadPlugin(pluginDir, {
    locale: 'zh-CN',
    nativeSend: createFakeGateway(),
  })
  await flushMicrotasks()

  const pageData = await harness.hook('view.data', { view: 'status', params: {}, locale: 'zh-CN' })
  assert.equal(pageData.title, 'Kettu 网关')
  assert.ok(pageData.fields.some((f) => f.value === 'http://127.0.0.1:18425'))
  assert.ok(pageData.actions.some((a) => a.id === 'open-console' && a.open?.view === 'console'))

  const fallbackData = await harness.hook('view.data', { view: 'status-fallback', params: {}, locale: 'en' })
  assert.equal(fallbackData.title, 'Kettu Gateway')
  assert.ok(!fallbackData.actions.some((a) => a.id === 'open-console'))

  const openRes = await harness.hook('action.run', { action: 'open-console', locale: 'en' })
  assert.deepEqual(openRes, { open: { view: 'console' } })

  const copyRes = await harness.hook('action.run', { action: 'copy-gateway-url', locale: 'en' })
  assert.match(copyRes.notice, /127\.0\.0\.1:18425/)
  assert.equal(harness.clipboard(), 'http://127.0.0.1:18425')
})

test('upstreams.fetchIcon forwards via ui.message to native.send and returns icon payload', async () => {
  const received = []
  const harness = loadPlugin(pluginDir, {
    locale: 'zh-CN',
    nativeSend: createFakeGateway({
      'upstreams.fetchIcon': (params, message) => {
        received.push({ method: message.method, params })
        return {
          iconDataUrl: 'data:image/png;base64,iVBORw0KGgo=',
          sourceUrl: 'https://api.example.com/favicon.ico',
        }
      },
    }),
  })
  await flushMicrotasks()

  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'zh-CN',
    frame: 'frame-icon',
    message: {
      type: 'rpc',
      reqId: 'p-icon-1',
      method: 'upstreams.fetchIcon',
      params: { url: 'https://api.example.com/v1' },
    },
  })
  await flushMicrotasks()

  assert.equal(received.length, 1)
  assert.equal(received[0].method, 'upstreams.fetchIcon')
  assert.deepEqual(received[0].params, { url: 'https://api.example.com/v1' })

  const reply = harness.posted.find((p) => p.frame === 'frame-icon' && p.message?.reqId === 'p-icon-1')
  assert.ok(reply, 'should reply to originating frame')
  assert.equal(reply.message.type, 'rpc.result')
  assert.equal(reply.message.ok, true)
  assert.equal(reply.message.result.iconDataUrl, 'data:image/png;base64,iVBORw0KGgo=')
  assert.equal(reply.message.result.sourceUrl, 'https://api.example.com/favicon.ico')
})

test('sidebar.page gateway-home badge clears when running and highlights on unexpected exit', async () => {
  const harness = loadPlugin(pluginDir, {
    locale: 'en',
    nativeSend: createFakeGateway(),
  })
  await flushMicrotasks()

  // Running cleanly -> no badge
  assert.equal(harness.badges.has('gateway-home'), false)

  // Unexpected native exit -> dot badge on gateway-home
  await harness.native.exit({ outcome: 'ended', exitCode: 1 })
  await flushMicrotasks()
  assert.equal(harness.badges.get('gateway-home'), true)

  // Gateway restarts via background.wake -> badge cleared
  await harness.emit('background.wake', {})
  await flushMicrotasks()
  assert.equal(harness.native.running, true)
  assert.equal(harness.badges.has('gateway-home'), false)
})

test('upstreams.presets forwards to the gateway and returns the preset table', async () => {
  const received = []
  const presets = [
    { id: 'openai', name: 'OpenAI', kind: 'vendor', chat: 'https://api.openai.com/v1' },
    { id: 'ollama', name: 'Ollama', kind: 'local', chat: 'http://127.0.0.1:11434/v1', noKey: true },
  ]
  const harness = loadPlugin(pluginDir, {
    locale: 'en',
    nativeSend: createFakeGateway({
      'upstreams.presets': (params, message) => {
        received.push({ method: message.method, params })
        return { presets }
      },
    }),
  })
  await flushMicrotasks()

  await harness.emit('ui.message', {
    view: 'console',
    params: {},
    locale: 'en',
    frame: 'frame-presets',
    message: { type: 'rpc', reqId: 'p-presets', method: 'upstreams.presets' },
  })
  await flushMicrotasks()

  assert.equal(received.length, 1)
  assert.equal(received[0].method, 'upstreams.presets')
  const reply = harness.posted.find((p) => p.frame === 'frame-presets' && p.message?.reqId === 'p-presets')
  assert.ok(reply)
  assert.equal(reply.message.ok, true)
  assert.equal(reply.message.result.presets.length, 2)
  assert.equal(reply.message.result.presets[0].id, 'openai')
})

test('oauth.start / oauth.poll / oauth.cancel forward through the bridge unchanged', async () => {
  const calls = []
  const harness = loadPlugin(pluginDir, {
    locale: 'en',
    nativeSend: createFakeGateway({
      'oauth.start': (params, message) => {
        calls.push(message.method)
        return {
          flowId: 'f-1',
          kind: 'device_code',
          verificationUri: 'https://github.com/login/device',
          userCode: 'ABCD-1234',
          expiresIn: 900,
          interval: 5,
        }
      },
      'oauth.poll': (params, message) => {
        calls.push(message.method)
        return { flowId: 'f-1', state: 'pending', userCode: 'ABCD-1234' }
      },
      'oauth.cancel': (params, message) => {
        calls.push(message.method)
        return { cancelled: true }
      },
    }),
  })
  await flushMicrotasks()

  const send = async (method, params, reqId) => {
    await harness.emit('ui.message', {
      view: 'console',
      params: {},
      locale: 'en',
      frame: 'frame-oauth',
      message: { type: 'rpc', reqId, method, params },
    })
    await flushMicrotasks()
    return harness.posted.find((p) => p.frame === 'frame-oauth' && p.message?.reqId === reqId)
  }

  const start = await send('oauth.start', { upstreamId: 'copilot', authType: 'oauth_copilot' }, 'p-oauth-1')
  assert.equal(start.message.ok, true)
  assert.equal(start.message.result.userCode, 'ABCD-1234')
  assert.equal(start.message.result.kind, 'device_code')

  const poll = await send('oauth.poll', { flowId: 'f-1' }, 'p-oauth-2')
  assert.equal(poll.message.result.state, 'pending')

  const cancel = await send('oauth.cancel', { flowId: 'f-1' }, 'p-oauth-3')
  assert.equal(cancel.message.result.cancelled, true)

  assert.deepEqual(calls, ['oauth.start', 'oauth.poll', 'oauth.cancel'])
})

test('index.html is CSP-safe, uses DOM builders only, and ships >= 80 presets', () => {
  const htmlPath = path.join(pluginDir, 'sh.kettu', 'ui', 'index.html')
  const src = fs.readFileSync(htmlPath, 'utf8')
  const match = src.match(/<script>([\s\S]*?)<\/script>/i)
  assert.ok(match, 'inline <script> block must exist')
  const code = match[1]

  // 1. Must be syntactically valid JavaScript
  assert.doesNotThrow(() => new vm.Script(code, { filename: 'index.html' }), 'index.html script must parse')

  // 2. No dangerous DOM sinks (build every node via createElement/svgEl + text nodes)
  assert.ok(!/\.innerHTML\s*=/.test(code), 'must not assign innerHTML')
  assert.ok(!/\.outerHTML\s*=/.test(code), 'must not assign outerHTML')
  assert.ok(!/\bdocument\.write\s*\(/.test(code), 'must not document.write')

  // 3. No network from the page
  assert.ok(!/\bfetch\s*\(/.test(code), 'must not call fetch')
  assert.ok(!/XMLHttpRequest/.test(code), 'must not use XMLHttpRequest')
  assert.ok(!/new\s+WebSocket/.test(code), 'must not open a WebSocket')

  // 4. Zero inline event handlers and zero external resource loads in the markup
  assert.ok(!/\son[a-z]+\s*=\s*["']/i.test(src), 'no inline on* handlers')
  assert.ok(!/<script[^>]+\bsrc=/i.test(src), 'no external <script src>')
  assert.ok(!/<link[^>]+\bhref\s*=\s*["']https?:/i.test(src), 'no external <link href>')
  assert.ok(!/@import\s+url\(\s*["']?https?:/i.test(src), 'no external CSS @import')

  // 5. Search wording unified to 查找 (never 筛选)
  assert.ok(!src.includes('筛选'), 'UI must not use the word 筛选')

  // 6. Full Magpie-style preset table with region variants (>= 80) and RPC fallback wiring
  const presetCount = (code.match(/P\('/g) || []).length
  assert.ok(presetCount >= 80, `builtin preset count ${presetCount} must be >= 80`)
  assert.ok(/upstreams\.presets/.test(code), 'upstreams.presets RPC fallback must be wired')

  // 7. Trusted Types default policy is installed
  assert.ok(/trustedTypes/.test(code) && /createPolicy\('default'/.test(code), 'trustedTypes default policy required')
})

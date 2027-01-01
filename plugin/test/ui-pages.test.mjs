// Seven-page smoke and performance-gate tests for the built single-file UI
// (plugin/sh.kettu/ui/index.html), driven in jsdom through an injected
// KettuPage fixture (synthetic /api responses, no network).
//
// Gates covered here:
//   - the three groups and seven pages render, with the upstream content;
//   - the embedded settings live on Gateway and Masking;
//   - hidden pages get 0 DOM writes when host events / reloads arrive;
//   - a hidden document gets 0 DOM writes; events flush on return;
//   - idle on a settled page produces no DOM writes;
//   - icons are data: URLs from the bridge;
//   - in-page nav clicks are cheap.
import { test, before, after } from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { JSDOM, VirtualConsole } from 'jsdom'
import { fixture, offlineHost } from '../../scripts/ui-perf-fixture.mjs'

const golden = fixture()
// Local model lookup state as the gateway now reports it by default (off,
// supported, not downloaded yet). Clicking On must POST do:"on" at once.
golden['privacy-model'] = {
  on: false, model: 'astrlink-guard', supported: true, managedWeights: true,
  installed: false, downloading: false, failed: '', size: 38958270, folder: '/tmp/models',
  minScore: 0.8, defaultScore: 0.8,
  models: [
    { id: 'astrlink-guard', name: 'AstrLink Guard', size: 38958270, installed: false, supported: true, managedWeights: true },
    { id: 'privacy-filter', name: 'Privacy Filter', size: 0, installed: false, supported: true },
  ],
}
const goldenKeys = JSON.parse(JSON.stringify(golden['caller-keys'].keys))
const createdKey = {
  id: 'key-new', name: 'Laptop', masked: 'sk-magpie-key-…c0ffee', off: false,
  readOnly: false, admin: '', browser: false, library: '', memory: '', models: [], accounts: [], quotas: [],
  mcp: [], group: '', serviceTier: '', routing: '', redact: '', effortMin: '', effortMax: '', kinds: [],
  lan: false, issuer: '', expires: '', created: '2026-12-26T00:00:00.000Z', lastUsed: '', spend: null,
}
golden['caller-keys/add-key'] = { keys: [...goldenKeys, createdKey], accountNames: {}, accountGroups: [], usageHidden: false, skydive: false, secret: 'sk-magpie-key-created-once-123456' }
golden['caller-keys/copy-key'] = { keys: [...goldenKeys, createdKey], secret: 'sk-magpie-key-created-once-123456' }
const host = offlineHost(golden)

const here = path.dirname(fileURLToPath(import.meta.url))
const pageFile = path.resolve(here, '../sh.kettu/ui/index.html')
const html = fs.readFileSync(pageFile, 'utf8')
const wait = (ms) => new Promise((r) => setTimeout(r, ms))

const VIEWS = ['providers', 'routing', 'groups', 'gateway', 'usage', 'masking', 'plugins']
const WATCH_IDS = ['agents', 'settings', 'sessions', 'library', 'artifacts', 'gallery', 'skydive', ...VIEWS]
const EMBED = {
  gateway: ['portList', 'lanList', 'allowList', 'mtlsList', 'httpsList', 'corsList', 'netMore'],
  masking: ['maskMasterList', 'findList', 'redactList', 'maskActList', 'maskTryList', 'shareList', 'discoveryList', 'signInOpenList', 'privacyMore'],
}

let dom
let w
let d
const errors = []

function installPolyfills(window) {
  window.kettu = host
  window.matchMedia = (q) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} })
  window.ResizeObserver = class { observe() {} unobserve() {} disconnect() {} }
  window.IntersectionObserver = class { observe() {} unobserve() {} disconnect() {} takeRecords() { return [] } }
  if (!window.CSS) window.CSS = {}
  window.CSS.escape = (s) => String(s).replace(/[^a-zA-Z0-9_-]/g, (c) => '\\' + c)
  const EP = window.Element.prototype
  EP.animate = function () { return { finished: Promise.resolve(), cancel() {}, finish() {}, pause() {}, play() {}, addEventListener() {}, onfinish: null } }
  EP.getAnimations = function () { return [] }
  EP.scrollIntoView = function () {}
  EP.setPointerCapture = function () {}
  EP.releasePointerCapture = function () {}
  EP.getBoundingClientRect = function () { return { x: 0, y: 0, top: 0, left: 0, right: 100, bottom: 30, width: 100, height: 30, toJSON() { return this } } }
  EP.getClientRects = function () { return [{ x: 0, y: 0, top: 0, left: 0, right: 100, bottom: 30, width: 100, height: 30 }] }
  window.HTMLElement.prototype.scrollTo = function () {}
  window.HTMLElement.prototype.scrollBy = function () {}
  window.HTMLElement.prototype.showPopover = function () {}
  window.HTMLElement.prototype.hidePopover = function () {}
  window.Image = window.HTMLImageElement
  Object.defineProperty(window.navigator, 'clipboard', { value: { writeText: () => Promise.resolve(), readText: () => Promise.resolve('') }, configurable: true })
  window.requestIdleCallback = (fn) => setTimeout(() => fn({ didTimeout: false, timeRemaining: () => 50 }), 1)
  window.cancelIdleCallback = (id) => clearTimeout(id)
  window.visualViewport = { addEventListener() {}, width: 1440, height: 900 }
  window.scrollTo = () => {}
  window.SVGElement.prototype.getBBox = function () { return { x: 0, y: 0, width: 20, height: 20 } }
}

async function waitFor(fn, label, timeout = 12000) {
  const t0 = Date.now()
  while (Date.now() - t0 < timeout) {
    try {
      if (fn()) return true
    } catch {
      /* DOM may be mid-render */
    }
    await wait(40)
  }
  throw new Error('timed out waiting for ' + label + ' (status=' + JSON.stringify(d.querySelector('#status')?.textContent || '') + ')')
}

const textOf = (id) => (d.querySelector('#view-' + id)?.textContent || '').replace(/\s+/g, ' ')
const countRows = (sel, root = d) => root.querySelectorAll(sel).length

function watchViews(ids = WATCH_IDS) {
  const counts = Object.fromEntries(ids.map((id) => [id, 0]))
  const targets = Object.fromEntries(ids.map((id) => [id, {}]))
  const obs = []
  for (const id of ids) {
    const el = d.querySelector('#view-' + id)
    if (!el) continue
    const mo = new w.MutationObserver((recs) => {
      counts[id] += recs.length
      for (const r of recs.slice(0, 12)) {
        const t = r.target.nodeType === 1 ? r.target : r.target.parentNode
        const key = (t && (t.id || String(t.className || '').slice(0, 28) || t.tagName)) + ':' + r.type + (r.attributeName ? ':' + r.attributeName : '')
        targets[id][key] = (targets[id][key] || 0) + 1
      }
    })
    mo.observe(el, { childList: true, subtree: true, attributes: true, characterData: true })
    obs.push(mo)
  }
  return {
    counts,
    targets,
    reset() {
      for (const id of ids) {
        counts[id] = 0
        targets[id] = {}
      }
    },
    stop() {
      for (const mo of obs) mo.disconnect()
      obs.length = 0
    },
  }
}

const watch = { stop() {}, reset() {}, counts: {}, targets: {} }

before(async () => {
  const vc = new VirtualConsole()
  vc.on('jsdomError', (e) => errors.push('jsdomError: ' + (e && (e.stack || e.message || String(e))).slice(0, 800)))
  vc.on('error', (...a) => errors.push('console.error: ' + a.map((x) => (x && x.stack) || String(x)).join(' ').slice(0, 800)))
  dom = new JSDOM(html, {
    runScripts: 'dangerously',
    pretendToBeVisual: true,
    url: 'http://localhost/',
    virtualConsole: vc,
    beforeParse: installPolyfills,
  })
  w = dom.window
  d = w.document
  await waitFor(() => {
    if (!w.__kgBridge || countRows('#view-providers .row.provider') < 5) return false
    const gw = d.querySelector('#kgGatewaySettings')
    const mask = d.querySelector('#kgMaskSettings')
    return !!gw && !!mask && gw.textContent.includes('网关设置') && gw.textContent.includes('局域网') && gw.textContent.includes('网页') && mask.textContent.includes('脱敏设置') && mask.textContent.includes('要遮什么')
  }, 'boot + providers + translated embeds')
  await wait(600)
})

after(async () => {
  watch.stop()
  try {
    dom.window.close()
  } catch {
    /* already closed */
  }
})

test('shell: three nav groups, seven pages, no removed pages, zero errors', () => {
  assert.ok(d.querySelector('#nav'))
  const groups = [...d.querySelectorAll('#nav .nav-gl')].map((e) => e.textContent.trim())
  assert.deepEqual(groups, ['我的模型', '观测', '扩展'])
  const entries = [...d.querySelectorAll('#nav button[data-view]')].map((b) => [b.dataset.gl, b.dataset.view, b.textContent.trim()])
  assert.deepEqual(entries, [
    ['models', 'providers', '供应商'],
    ['models', 'routing', '路由'],
    ['models', 'groups', '路由组'],
    ['models', 'gateway', '网关'],
    ['insights', 'usage', '用量'],
    ['insights', 'masking', '脱敏'],
    ['extend', 'plugins', '插件'],
  ])
  // Every page host exists; pages dropped from the Kettu port are hidden.
  for (const v of VIEWS) assert.ok(d.querySelector('#view-' + v), 'missing #view-' + v)
  for (const gone of ['agents', 'settings', 'library', 'sessions', 'artifacts', 'gallery', 'skydive']) {
    const el = d.querySelector('#view-' + gone)
    if (el) assert.equal(el.hidden, true, '#view-' + gone + ' must stay hidden')
  }
  assert.equal(d.querySelector('#kgBootError')?.textContent || '', '')
  assert.equal(d.querySelector('#status')?.textContent || '', '')
  assert.equal(errors.length, 0, errors.join('\n'))
  assert.ok(!('__KG_GOLDEN' in w))
  assert.equal(w.kettu, host)
  assert.equal(host.calls.filter(k => k === '/api/state').length, 1)
  assert.equal(host.calls.filter(k => k === '/api/providers').length, 1)
  for (const path of ['/api/groups', '/api/gateway/trace', '/api/usage/quotas/history', '/api/usage/checkins/off', '/api/agents/cli', '/api/agents/install', '/api/davsync', '/api/privacy-model', '/api/autobackup']) {
    assert.ok(!host.calls.includes(path), 'eager off-page read: ' + path)
  }
  assert.equal(countRows('#kgGatewaySettings #portList .row, #kgMaskSettings #redactList .row'), 0, 'do not build hidden settings rows')
  assert.ok(w.__kgBridge.stats().dropped === 0)
  // Mock traffic stayed within the bridge's cap: no drops, nothing queued.
  assert.equal(w.__kgBridge.stats().queued, 0)
  // Navigation guard ran first and history methods never change the URL.
  assert.equal(w.__kgNavGuard, true)
  assert.equal(typeof w.__kgNoop, 'function')
  assert.equal(w.__kgNoop(), undefined)
  const hrefBefore = w.location.href
  assert.equal(w.history.replaceState({ view: 'groups' }, '', '?view=groups'), undefined)
  assert.equal(w.history.pushState({ view: 'usage' }, '', '?view=usage'), undefined)
  assert.equal(w.location.href, hrefBefore, 'history no-ops must not change the page URL')
})

test('embedded settings: Gateway network and Masking privacy blocks', () => {
  const gw = d.querySelector('#view-gateway #kgGatewaySettings')
  assert.ok(gw, 'Gateway embed missing')
  assert.equal(gw.classList.contains('kg-embed'), true)
  for (const id of EMBED.gateway) {
    const el = d.querySelector('#' + id)
    assert.ok(el, '#' + id + ' missing')
    assert.equal(gw.contains(el), true, '#' + id + ' must live inside the Gateway embed')
  }
  const gwText = gw.textContent.replace(/\s+/g, ' ')
  assert.match(gwText, /网关设置/)
  assert.match(gwText, /局域网/)
  assert.match(gwText, /网页/)
  assert.doesNotMatch(gwText, /Gateway settings/) // translated by setLocale

  const mask = d.querySelector('#view-masking #kgMaskSettings')
  assert.ok(mask, 'Masking embed missing')
  assert.equal(mask.classList.contains('kg-embed'), true)
  for (const id of EMBED.masking) {
    const el = d.querySelector('#' + id)
    assert.ok(el, '#' + id + ' missing')
    assert.equal(mask.contains(el), true, '#' + id + ' must live inside the Masking embed')
  }
  const maskText = mask.textContent.replace(/\s+/g, ' ')
  assert.match(maskText, /脱敏设置/)
  assert.match(maskText, /怎么找/)
  assert.match(maskText, /要遮什么/)
  assert.match(maskText, /发现敏感值时/)
  assert.doesNotMatch(maskText, /Masking settings/)

  // Removed pages have no visible content host carrying the old Settings view.
  assert.equal(d.querySelector('#view-settings').hidden, true)
})

test('sandboxed page copy uses the plugin host clipboard, not navigator.clipboard', async () => {
  const before = host.calls.length
  const res = await w.fetch('/api/copy', { method: 'POST', body: JSON.stringify({ text: 'copied text' }) })
  assert.equal(res.status, 204)
  assert.ok(host.calls.slice(before).includes('kettu.openExternal'), 'copy goes through kettu.openExternal (mode copy)')
  const empty = await w.fetch('/api/copy', { method: 'POST', body: JSON.stringify({ text: '' }) })
  assert.equal(empty.status, 400)
})

test('a second navigation cancels a cold mount before any routing poll', async () => {
  const start = host.calls.length
  const route = w.show('routing')
  assert.equal(d.getElementById('view-routing').hidden, false)
  assert.ok(d.querySelector('#view-routing [role=progressbar]'))
  assert.equal(await w.show('providers'), true)
  assert.equal(await route, false)
  await wait(150)
  assert.equal(d.querySelector('#view-routing [role=progressbar]'), null)
  assert.ok(!host.calls.slice(start).includes('/api/gateway/trace'))
  assert.equal(d.getElementById('view-providers').hidden, false)
})

test('each of the seven pages renders its upstream content', async () => {
  const checks = {
    providers: () => {
      const t = textOf('providers')
      return countRows('#view-providers .row.provider') >= 5 && t.includes('添加供应商') && t.includes('Claude') && t.includes('OpenAI') && t.includes('OpenRouter') && t.includes('Ollama') && t.includes('Gemini')
    },
    routing: () => {
      const t = textOf('routing')
      return t.includes('等待请求') && t.includes('路由') && t.includes('128') && t.includes('改道') && !d.querySelector('#rtToSet')
    },
    groups: () => {
      const t = textOf('groups')
      return countRows('#view-groups .rt-group') >= 3 && t.includes('主力组') && t.includes('快速组') && t.includes('本地模型')
    },
    gateway: () => {
      const t = textOf('gateway')
      const embed = d.querySelector('#view-gateway #kgGatewaySettings')
      return t.includes('运行中') && t.includes('局域网共享') && t.includes('网关密钥') && !!embed && embed.textContent.includes('网关设置') && !!d.querySelector('#kgGatewaySettings #portList')
    },
    usage: () => {
      const t = textOf('usage')
      return t.includes('概览') && t.includes('请求') && t.includes('今天') && t.includes('$27.36') && t.includes('Claude') && !d.querySelector('#usageToSet')
    },
    masking: () => {
      const t = textOf('masking')
      const embed = d.querySelector('#view-masking #kgMaskSettings')
      return t.includes('没让厂商看到的') && t.includes('已脱敏') && countRows('#view-masking .msk-row') >= 1 && !!embed && embed.textContent.includes('脱敏设置') && !!d.querySelector('#kgMaskSettings #maskMasterList')
    },
    plugins: () => {
      const t = textOf('plugins')
      return t.includes('内置') && t.includes('发现') && t.includes('已安装') && t.includes('路由')
    },
  }
  for (const v of VIEWS) {
    const btn = d.querySelector(`#nav [data-view="${v}"]`)
    btn.click()
    await waitFor(() => d.querySelector('#view-' + v).hidden === false && checks[v](), 'page ' + v)
    if (v === 'gateway') {
      await waitFor(() => ['portList', 'lanList', 'corsList', 'netMoreList'].every(id => d.getElementById(id).childElementCount), 'active gateway controls')
    }
    if (v === 'masking') {
      await waitFor(() => ['findList', 'redactList', 'maskActList', 'shareList', 'maskTryList', 'discoveryList', 'signInOpenList'].every(id => d.getElementById(id).childElementCount), 'active masking controls')
      assert.ok(d.querySelector('#kgMaskSettings #privacyMore #skillCheckRow button'), 'advanced plugin and skill checks')
      assert.ok(d.querySelector('#kgMaskSettings #maskMasterRow button'), 'masking switch')
      // The Providers page's notices and sign-in sheet link to these rows.
      assert.ok(d.querySelector('#kgMaskSettings #discoveryList .row'), 'subscription accounts row embedded')
      assert.ok(d.querySelector('#kgMaskSettings #signInOpenRow'), 'sign-in pages row embedded')
      assert.ok(d.querySelector('#kgMaskSettings #hideRequestTextRow'), 'show request content row embedded')
    }
    // Exactly one page is visible, and the nav marks it.
    const visible = VIEWS.filter((id) => !d.querySelector('#view-' + id).hidden)
    assert.deepEqual(visible, [v])
    // In the top-bar layout (jsdom has no media match) upstream marks
    // Routing for the Routing groups sub-page; in the sidebar layout Groups
    // is its own entry. Either way exactly one entry is active.
    const expectedActive = v === 'groups' ? 'routing' : v
    const active = [...d.querySelectorAll('#nav button[data-view]')].filter((b) => b.classList.contains('on') || b.getAttribute('aria-current') === 'page').map((b) => b.dataset.view)
    assert.deepEqual(active, [expectedActive], 'nav active state for ' + v)
    assert.equal(d.querySelector('#view-' + v).getAttribute('aria-hidden') || null, null)
  }
  // Leave the suite on Providers for the hidden-write gates.
  d.querySelector('#nav [data-view="providers"]').click()
  await waitFor(() => d.querySelector('#view-providers').hidden === false, 'back to providers')
  await wait(800)
  assert.equal(d.querySelector('#status')?.textContent || '', '')
  assert.equal(errors.length, 0, errors.join('\n'))
})

test('in-page nav switch is cheap and icons are bridge data: URLs', async () => {
  // Icons never point at a network address.
  const imgs = [...d.querySelectorAll('.view img')]
  const iconImgs = imgs.filter((img) => /(^|\/)icons\//.test(img.getAttribute('src') || '') || (img.getAttribute('src') || '').startsWith('data:'))
  for (const img of imgs) {
    const src = img.getAttribute('src') || ''
    if (!src) continue
    assert.match(src, /^(data:|blob:)/, 'img must not load over the network: ' + src.slice(0, 80))
  }
  const masks = [...d.querySelectorAll('.view [style*="--i"]')].filter((el) => /data:image/.test(el.style.getPropertyValue('--i') || ''))
  assert.ok(iconImgs.length + masks.length > 0, 'expected bridge-provided icons in the page')

  // Warm pass: open every page once so its lazy module is already in memory,
  // then time the synchronous click handler of a second pass (the same path
  // a reader takes when moving between pages).
  const navOrder = ['routing', 'groups', 'gateway', 'usage', 'masking', 'plugins', 'providers']
  for (const v of navOrder) {
    d.querySelector(`#nav [data-view="${v}"]`).click()
    await waitFor(() => d.querySelector('#view-' + v).hidden === false, 'warm ' + v)
    await wait(200)
  }
  const timings = []
  for (const v of navOrder) {
    const btn = d.querySelector(`#nav [data-view="${v}"]`)
    const t0 = w.performance.now()
    btn.click()
    timings.push([v, +(w.performance.now() - t0).toFixed(1)])
    await wait(160)
  }
  const worst = Math.max(...timings.map((t) => t[1]))
  // jsdom (and parallel test processes) add overhead the real webview does
  // not; headless Edge measures the same synchronous click at <=30 ms, under
  // the 50 ms gate. Keep a loose ceiling here so the smoke test is not flaky.
  assert.ok(worst < 150, `nav click synchronous work exceeded 150ms in jsdom: ${JSON.stringify(timings)}`)
  await wait(800)
  assert.equal(d.querySelector('#status')?.textContent || '', '')
})

test('hidden pages: 0 DOM writes on host events while Providers is shown', async () => {
  await waitFor(() => d.querySelector('#view-providers').hidden === false && countRows('#view-providers .row.provider') >= 5, 'providers ready')
  await wait(1200) // let boot's background reads settle
  const obj = watchViews()
  Object.assign(watch, obj)
  watch.reset()
  w.__kgBridge.__onHostMessage({ type: 'event', event: 'state' })
  w.__kgBridge.__onHostMessage({ type: 'event', event: 'usage' })
  w.__kgBridge.__onHostMessage({ type: 'event', event: 'plugin.install' })
  await wait(1500)
  await wait(30)
  const hidden = WATCH_IDS.filter((v) => v !== 'providers')
  for (const v of hidden) assert.equal(watch.counts[v], 0, `hidden ${v} was written: ${JSON.stringify(watch.targets[v])}`)
  assert.ok(watch.counts.providers > 0, 'the visible Providers page should refresh from the state event')
  watch.stop()
  assert.equal(d.querySelector('#status')?.textContent || '', '')
})

test('hidden pages: 0 DOM writes on host events while Gateway is shown; idle is quiet', async () => {
  d.querySelector('#nav [data-view="gateway"]').click()
  await waitFor(() => d.querySelector('#view-gateway').hidden === false, 'gateway visible')
  await wait(1800) // let trace polling and reads settle
  const obj = watchViews()
  Object.assign(watch, obj)
  watch.reset()
  w.__kgBridge.__onHostMessage({ type: 'event', event: 'state' })
  w.__kgBridge.__onHostMessage({ type: 'event', event: 'usage' })
  w.__kgBridge.__onHostMessage({ type: 'event', event: 'plugin.install' })
  await wait(1500)
  await wait(30)
  for (const v of WATCH_IDS.filter((x) => x !== 'gateway')) {
    assert.equal(watch.counts[v], 0, `hidden ${v} was written: ${JSON.stringify(watch.targets[v])}`)
  }
  // Idle: nothing at all is redrawn on any page.
  watch.reset()
  await wait(1600)
  await wait(30)
  for (const v of WATCH_IDS) assert.equal(watch.counts[v], 0, `idle ${v} wrote: ${JSON.stringify(watch.targets[v])}`)
  watch.stop()
  assert.equal(d.querySelector('#status')?.textContent || '', '')
})

test('listener failure and recovery override stale provider data on both gateway labels', async () => {
  const side = d.querySelector('#sideGw')
  const card = () => d.querySelector('#gateway .state').textContent
  const listener = running => w.__kgBridge.__onHostMessage({ type: 'event', event: 'state', data: { running, baseUrl: golden.providers.gateway.url } })
  const runningLabel = card()
  listener(false)
  await waitFor(() => side.classList.contains('off') && card() !== runningLabel, 'stopped on both labels')
  const stoppedLabel = side.dataset.state
  assert.equal(d.querySelector('#gateway .gw-chat'), null)
  listener(true)
  await waitFor(() => !side.classList.contains('off') && card() === runningLabel, 'listener recovered')
  assert.notEqual(side.dataset.state, stoppedLabel)
  assert.ok(d.querySelector('#gateway .gw-chat'))
})

test('hidden document: 0 DOM writes; deferred host events flush once visible', async () => {
  // Start on Providers so the flush is observable there.
  d.querySelector('#nav [data-view="providers"]').click()
  await waitFor(() => d.querySelector('#view-providers').hidden === false, 'providers visible')
  await wait(900)
  const obj = watchViews()
  Object.assign(watch, obj)
  watch.reset()
  Object.defineProperty(d, 'hidden', { configurable: true, get: () => true })
  d.dispatchEvent(new w.Event('visibilitychange'))
  w.__kgBridge.__onHostMessage({ type: 'event', event: 'state' })
  w.__kgBridge.__onHostMessage({ type: 'event', event: 'usage' })
  w.__kgBridge.__onHostMessage({ type: 'event', event: 'plugin.install' })
  await wait(1200)
  await wait(30)
  for (const v of WATCH_IDS) assert.equal(watch.counts[v], 0, `hidden document wrote ${v}: ${JSON.stringify(watch.targets[v])}`)
  assert.equal(d.querySelector('#status')?.textContent || '', '')

  // Back in sight: the pending state event runs once, Providers redraws,
  // and no other page is touched.
  const before = host.calls.length
  Object.defineProperty(d, 'hidden', { configurable: true, get: () => false })
  d.dispatchEvent(new w.Event('visibilitychange'))
  await wait(1200)
  await wait(30)
  assert.ok(watch.counts.providers > 0, 'deferred state event should redraw the visible Providers page')
  for (const path of ['/api/state', '/api/providers']) assert.equal(host.calls.slice(before).filter(k => k === path).length, 1, 'one resume refresh: ' + path)
  for (const v of WATCH_IDS.filter((x) => x !== 'providers')) {
    assert.equal(watch.counts[v], 0, `flush wrote hidden ${v}: ${JSON.stringify(watch.targets[v])}`)
  }
  watch.stop()
  assert.equal(d.querySelector('#status')?.textContent || '', '')
  assert.equal(errors.length, 0, errors.join('\n'))
})

test('a superseded state read cannot repaint on return or start a second provider load', async () => {
  const post = host.postMessage
  let held
  host.postMessage = msg => {
    if (!held && msg.params.path === '/api/state') held = msg
    else post(msg)
  }
  try {
    host.listeners.message({ type: 'event', event: 'state' })
    await waitFor(() => held, 'outstanding state snapshot')
    const before = host.calls.length
    const seenTitles = []
    const title = new w.MutationObserver(records => {
      for (const r of records) for (const n of r.addedNodes) seenTitles.push(n.textContent)
    })
    title.observe(d.querySelector('title'), { childList: true, subtree: true })
    Object.defineProperty(d, 'hidden', { configurable: true, value: true })
    d.dispatchEvent(new w.Event('visibilitychange'))
    const stale = { ...golden.state, settings: { ...golden.state.settings, name: 'obsolete-ui-snapshot' } }
    host.listeners.message({ type: 'rpc.result', reqId: held.reqId, ok: true, result: { status: 200, body: JSON.stringify(stale) } })
    for (let i = 0; i < 20; i++) host.listeners.message({ type: 'event', event: 'state', data: { i } })
    await wait(160)
    assert.equal(host.calls.length, before)
    assert.deepEqual(seenTitles, [])
    Object.defineProperty(d, 'hidden', { configurable: true, value: false })
    d.dispatchEvent(new w.Event('visibilitychange'))
    w.dispatchEvent(new w.Event('focus'))
    await waitFor(() => host.calls.slice(before).includes('/api/providers'), 'latest snapshot applied')
    await wait(180)
    title.disconnect()
    assert.ok(!seenTitles.some(s => s.includes('obsolete-ui-snapshot')))
    for (const path of ['/api/state', '/api/providers']) assert.equal(host.calls.slice(before).filter(k => k === path).length, 1)
  } finally { host.postMessage = post }
})

test('a usage burst reads the active overview once, not a new quota check for every event', async () => {
  await w.show('usage')
  await waitFor(() => d.querySelector('#stats .kpi:not(.loading-kpi)'), 'usage totals')
  await wait(250)
  const start = host.calls.length
  for (let i = 0; i < 12; ++i) {
    host.listeners.message({ type: 'event', event: 'usage', data: { i } })
    await wait(18)
  }
  await waitFor(() => host.calls.slice(start).includes('/api/usage'), 'coalesced overview update')
  await wait(180)
  const reads = host.calls.slice(start).filter(k => k === '/api/usage' || k.startsWith('/api/usage/quotas'))
  assert.deepEqual(reads, ['/api/usage'])
  await w.show('providers')
})

test('Gateway model search keeps matching rows, selection and IME composition', async () => {
  await w.show('gateway')
  const q = d.getElementById('findModel')
  await waitFor(() => q && !q.hidden && countRows('#gwModels .row.model') >= 5, 'model search')
  await wait(250)
  const row = [...d.querySelectorAll('#gwModels .row.model')].find(r => /Ollama/i.test(r.textContent))
  assert.ok(row)
  const all = countRows('#gwModels .row.model')
  q.focus()
  q.dispatchEvent(new w.CompositionEvent('compositionstart'))
  q.value = '拼'
  q.dispatchEvent(new w.InputEvent('input', { bubbles: true, isComposing: true }))
  await wait(60)
  assert.equal(countRows('#gwModels .row.model'), all)
  q.value = 'ollama'
  q.dispatchEvent(new w.CompositionEvent('compositionend'))
  await waitFor(() => countRows('#gwModels .row.model') < all, 'committed filter')
  assert.ok(row.isConnected)
  assert.equal(q, d.activeElement)
  assert.equal(q.value, 'ollama')
  q.dispatchEvent(new w.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
  assert.equal(countRows('#gwModels .row.model'), all)
  await w.show('providers')
})

test('the batched privacy observer still masks newly inserted text and changed tooltips', async () => {
  const was = w.hideAccounts.on()
  const card = d.createElement('div')
  const row = d.createElement('span')
  const example = 'offline-test' + '@example.invalid'
  try {
    w.hideAccounts.set(true)
    d.getElementById('view-providers').append(card)
    card.append(row)
    row.title = example
    row.textContent = example
    await waitFor(() => row.querySelector('.pii') && row.title !== example, 'masked label and tooltip')
    assert.ok(!row.textContent.includes(example))
    w.hideAccounts.set(false)
    assert.equal(row.title, example)
    assert.equal(row.textContent, example)
  } finally { card.remove(); w.hideAccounts.set(was) }
})

test('provider editor opens from a row and closes without leaving errors', async () => {
  d.querySelector('#nav [data-view="providers"]').click()
  await waitFor(() => d.querySelector('#view-providers').hidden === false && countRows('#view-providers .row.provider') >= 5, 'providers rows')
  const row = d.querySelector('#view-providers .row.provider')
  row.click()
  await waitFor(() => d.querySelector('#modal') && !d.querySelector('#modal').hidden && countRows('#modal input, #modal textarea, #modal select') > 5, 'provider editor modal')
  const title = (d.querySelector('#modal .dialog .ehead b, #modal .dialog h2')?.textContent || '').trim()
  assert.match(title, /Claude/)
  // "Change in Settings" points at Settings › General, which is not part of
  // the seven-page console; it must stay hidden rather than dead. It lives
  // in the Model settings sheet inside the editor.
  const modelSettings = [...d.querySelectorAll('#modal button')].find((b) => /Model settings|模型设置/.test(b.textContent))
  assert.ok(modelSettings, 'upstream Model settings button exists in the editor')
  modelSettings.click()
  await waitFor(() => [...d.querySelectorAll('#modal button')].some((b) => /Change in Settings|在设置中修改/.test(b.textContent)), 'model settings sheet')
  const change = [...d.querySelectorAll('#modal button')].find((b) => /Change in Settings|在设置中修改/.test(b.textContent))
  assert.equal(change.hidden, true)
  // Escape closes the Model settings sheet first, then the editor.
  for (let i = 0; i < 2 && d.querySelector('#modal').hidden !== true; i++) {
    d.dispatchEvent(new w.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await wait(250)
  }
  await waitFor(() => d.querySelector('#modal').hidden === true, 'modal close')
  assert.equal(d.querySelector('#status')?.textContent || '', '')
  assert.equal(errors.length, 0, errors.join('\n'))
})

test('Add catalog: sponsor exclusion, unique groups, cross-group search, bounded rows, IME and selection', async () => {
  const data = fixture(1200, 200)
  const probes = [
    ['partner', 'partner', { new: true }], ['vendor', 'paid', { sponsored: true }],
    ['relay', 'kilo', { noKey: true }], ['local', 'local', { noKey: true }],
    ['relay', 'relay', { responses: 'https://alternate.invalid/v1', anthropic: 'https://messages.invalid' }], ['vendor', 'vendor'], ['relay', 'openrouter'],
    ['relay', 'opencode-zen', { noKey: true }], ['relay', 'clinepass'], ['vendor', 'vendor'],
  ]
  for (const [kind, id, flags] of probes) {
    data.providers.presets.push({ kind, id, name: 'Probe ' + id, chat: 'https://probe.invalid', ...flags })
  }
  data.providers.presets.push({ kind: 'vendor', name: '国内版专属', id: 'demo-1199-cn', chat: 'https://cn.invalid/v1', responses: 'https://east.invalid' })
  const savedPresets = golden.providers.presets
  const savedListings = golden['plugins-listings']
  golden.providers.presets = data.providers.presets
  golden['plugins-listings'] = data['plugins-listings']
  await w.load(true)
  const row = d.querySelector('#providers .row.provider')
  d.getElementById('addProvider').click()
  const q = d.querySelector('.add-tools .find')
  const tiles = d.querySelector('#addSheet .tiles')
  assert.ok(q?.isConnected, 'the input is ready before laying out the catalog')
  assert.equal(d.querySelector('#providers .row.provider'), row, 'opening Add must not rebuild the added list')
  const input = (value, composing = false) => {
    q.value = value
    q.dispatchEvent(new w.InputEvent('input', { bubbles: true, isComposing: composing }))
  }
  const pick = () => tiles.querySelector('[data-pick="中文模型供应商 0"]')
  await waitFor(pick, 'first window of presets')
  const first = pick()
  assert.ok(first)
  assert.ok(countRows('.tile', tiles) < 250, 'window the long list')
  const page = d.querySelector('#addSheet[role=dialog]')
  assert.ok(page?.contains(tiles), 'the preset chooser owns the scroll area')
  function wheel(y) {
    page.dispatchEvent(new w.WheelEvent('wheel', { deltaY: y - page.scrollTop, bubbles: true }))
    page.scrollTop = y
    page.dispatchEvent(new w.Event('scroll'))
  }
  wheel(2100)
  await waitFor(() => first.dataset.pick !== '中文模型供应商 0', 'rebind scrolled slot')
  assert.ok(first.isConnected, 'a plain slot survives a long wheel scroll')
  assert.equal(first.querySelector('.n').textContent, first.dataset.pick)
  assert.ok(first.title.includes('vendor-' + first.dataset.pick.split(' ').at(-1) + '.invalid'))
  wheel(0)
  await waitFor(() => pick() === first, 'scroll back to first option')
  q.focus()
  q.dispatchEvent(new w.CompositionEvent('compositionstart'))
  input('zhong', true)
  await wait(70)
  assert.equal(pick(), first, 'no redraw or filtering inside a composition')
  q.value = '中文'
  q.dispatchEvent(new w.CompositionEvent('compositionend'))
  input('中文模型')
  await wait(80)
  assert.equal(pick(), first, 'unchanged results retain their nodes')
  input('PrObE')
  await waitFor(() => tiles.querySelector('[data-pick="Probe vendor"]'), 'cross-group search')
  assert.deepEqual([...tiles.querySelectorAll('.kind b')].map(b => [b.textContent,
    [...b.parentElement.nextElementSibling.querySelectorAll('.tile')].map(t => t.dataset.pick),
  ]), [
    ['官方直连 / Official', ['Probe vendor']],
    ['聚合平台 / Aggregators', ['Probe relay']],
    ['本地模型 / Local', ['Probe local']],
    ['免费额度 / Free tier', ['Probe kilo', 'Probe openrouter', 'Probe opencode-zen', 'Probe clinepass']],
  ])
  assert.equal(tiles.querySelector('.sponsor-me, .badge, [href^="mailto:"]'), null)
  assert.equal(d.getElementById('addProvider').classList.contains('has-new'), false)
  const filters = d.querySelector('.kg-catalog-filters')
  const responses = filters.querySelector('[data-protocol=responses]')
  assert.ok(responses.matches('button.text.action'), 'use the shared styled control')
  const anthropic = filters.querySelector('[data-protocol=anthropic]')
  const resultCount = filters.querySelector('[role=status]')
  const reset = filters.querySelector('button:last-child')
  assert.equal(filters.getAttribute('aria-label'), '按协议筛选 API 预设')
  assert.equal(resultCount.textContent, 'API 预设：7')
  responses.click()
  await waitFor(() => responses.getAttribute('aria-pressed') === 'true', 'protocol button')
  assert.equal(q.value, 'PrObE proto:responses')
  assert.equal(resultCount.textContent, 'API 预设：1')
  anthropic.click()
  await waitFor(() => anthropic.getAttribute('aria-pressed') === 'true', 'protocol intersection')
  assert.equal(countRows('.tile', tiles), 1)
  responses.click()
  await waitFor(() => responses.getAttribute('aria-pressed') === 'false', 'remove one protocol')
  assert.equal(q.value, 'PrObE proto:anthropic')
  input('PrObE PROTO:responses PROTO:responses')
  await waitFor(() => responses.getAttribute('aria-pressed') === 'true', 'typed protocol sync')
  responses.click()
  await waitFor(() => q.value === 'PrObE' && resultCount.textContent === 'API 预设：7', 'remove duplicate tokens')
  input('missing-provider proto:unknown')
  await waitFor(() => resultCount.textContent === 'API 预设：0', 'empty protocol result')
  assert.equal(reset.disabled, false)
  reset.click()
  await waitFor(() => reset.disabled, 'reset all filters')
  assert.equal(q.value, '')
  assert.equal(d.activeElement, q)
  assert.equal(responses.getAttribute('aria-pressed'), 'false')
  assert.equal(anthropic.getAttribute('aria-pressed'), 'false')
  assert.ok(countRows('.tile', tiles) < 250, 'reset retains virtualization')
  for (const [query, expected] of [
    ['免费　 OPENrouter', 'Probe openrouter'],
    ['probe PROTO:responses proto:anthropic', 'Probe relay'],
    ['probe Official', 'Probe vendor'],
    ['alternate.invalid', 'Probe relay'],
    ['demo-1199 proto:responses', '中文模型供应商 1199'],
    ['messages.invalid proto:chat', 'Probe relay'],
    ['demo-1199 国内版专属', '中文模型供应商 1199'],
  ]) {
    input(query)
    await waitFor(() => countRows('.tile', tiles) === 1 && tiles.querySelector('.tile').dataset.pick === expected, query)
  }
  input('国内版专属')
  await waitFor(() => countRows('.tile', tiles) === 1, 'China preset matched')
  assert.equal(tiles.querySelector('.tile').dataset.pick, '中文模型供应商 1199')
  assert.match(tiles.querySelector('.tile').title, /cn\.invalid/)
  assert.equal(d.activeElement, q)
  q.setSelectionRange(1, 3)
  d.dispatchEvent(new w.Event('visibilitychange'))
  await wait(200)
  assert.equal(d.querySelector('.add-tools .find'), q)
  assert.equal(q.value, '国内版专属')
  assert.deepEqual([q.selectionStart, q.selectionEnd], [1, 3])
  input('中文模型插件 199')
  await waitFor(() => tiles.querySelector('.none button:last-child'), 'no vendor: find a plugin')
  tiles.querySelector('.none button:last-child').click()
  await waitFor(() => textOf('plugins').includes('中文模型插件 199'), 'find plugin from the Add sheet')
  const pluginQ = d.querySelector('.pm-find input')
  assert.equal(pluginQ.value, '中文模型插件 199')
  const before = host.calls.length
  pluginQ.dispatchEvent(new w.CompositionEvent('compositionstart'))
  pluginQ.value = 'zhong'
  pluginQ.dispatchEvent(new w.InputEvent('input', { bubbles: true, isComposing: true }))
  await wait(450)
  assert.ok(!host.calls.slice(before).includes('/api/plugins/search'), 'do not send incomplete IME text')
  pluginQ.value = '中文模型插件 187'
  pluginQ.dispatchEvent(new w.CompositionEvent('compositionend'))
  pluginQ.dispatchEvent(new w.InputEvent('input', { bubbles: true }))
  await waitFor(() => textOf('plugins').includes('中文模型插件 187'), 'committed plugin lookup')
  assert.equal(d.querySelector('.pm-find input'), pluginQ)
  assert.equal(errors.length, 0, errors.join('\n'))
  // Hand the shared console back as it was: the real listings, and no
  // search left in the plugin page for the tests after this one.
  golden.providers.presets = savedPresets
  golden['plugins-listings'] = savedListings
  pluginQ.value = ''
  pluginQ.dispatchEvent(new w.InputEvent('input', { bubbles: true }))
  await waitFor(() => !d.querySelector('.pm-find input').value && countRows('#view-plugins .pm-card') > 0, 'discover restored')
})

test('a background console waits for visibility then boots the saved groups view without a routing trace', async () => {
  const data = fixture()
  data.uiState['magpie.lastView'] = 'groups'
  const hiddenHost = offlineHost(data)
  const other = new JSDOM(html, { runScripts: 'dangerously', pretendToBeVisual: true, url: 'http://localhost/',
    beforeParse(win) {
      installPolyfills(win)
      win.kettu = hiddenHost
      Object.defineProperty(win.document, 'hidden', { configurable: true, value: true })
    } })
  try {
    const doc = other.window.document
    await wait(80)
    assert.deepEqual(hiddenHost.calls, [])
    assert.equal(doc.querySelectorAll('.row.provider').length, 0)
    Object.defineProperty(doc, 'hidden', { configurable: true, value: false })
    doc.dispatchEvent(new other.window.Event('visibilitychange'))
    await waitFor(() => doc.querySelectorAll('#view-groups .rt-group').length >= 3, 'groups on visibility')
    assert.equal(doc.getElementById('view-groups').hidden, false)
    assert.equal(doc.querySelectorAll('#view-providers .row.provider').length, 0)
    assert.equal(hiddenHost.calls.filter(k => k === 'uiState.get').length, 1)
    assert.ok(!hiddenHost.calls.includes('/api/gateway/trace'))
  } finally { other.window.close() }
})

test('a second panel recovers both labels after a same-address restart without an event', async () => {
  function panel(running) {
    const data = fixture()
    data.uiState['magpie.lastView'] = 'gateway'
    const host = offlineHost(data), post = host.postMessage, reads = []
    const reply = (request, up) => host.listeners.message({ type: 'rpc.result', reqId: request.reqId, ok: true,
      result: { running: up, baseUrl: data.providers.gateway.url } })
    host.postMessage = msg => {
      if (msg.method !== 'gateway.status') return post(msg)
      reads.push(msg)
      if (reads.length === 1) reply(msg, running)
    }
    const dom = new JSDOM(html, { runScripts: 'dangerously', pretendToBeVisual: true, url: 'http://localhost/',
      beforeParse(win) { installPolyfills(win); win.kettu = host } })
    const doc = dom.window.document
    return { dom, reads, reply, card: () => doc.querySelector('#gateway .state')?.textContent,
      side: () => doc.querySelector('#sideGw')?.dataset.state, chat: () => doc.querySelector('#gateway .gw-chat') }
  }
  const first = panel(true), second = panel(false)
  try {
    await waitFor(() => first.chat() && second.card() && second.side() && second.reads.length === 2, 'second panel rechecks while stopped')
    assert.notEqual(second.card(), first.card())
    assert.notEqual(second.side(), first.side())
    assert.equal(second.chat(), null, 'provider data alone cannot prove recovery')
    second.reply(second.reads[1], true)
    await waitFor(() => second.card() === first.card() && second.side() === first.side() && second.chat(), 'both labels recover without a state event')
    assert.equal(first.reads.length, 1)
    assert.equal(second.reads.length, 2)
  } finally { second.dom.window.close(); first.dom.window.close() }
})

test('migration warns once after startup, only when visible, without exposing failure details', async () => {
  assert.equal(d.querySelector('.kg-native-toast'), null, 'ordinary startup is quiet')
  for (const [locale, error, expected, report] of [
    ['en-US', { code: -32001, data: { migrationReport: true } }, /Legacy import incomplete/, true],
    ['zh-CN', null, /旧配置导入未完成/, true],
    ['zh-CN', { code: -32000, message: 'Gateway RPC timeout' }, /未能完成旧配置迁移检查/, false],
    ['en-US', { code: -32000, message: 'Gateway exited' }, /Could not complete the legacy migration check/, false],
    ['en-US', { code: -32001, message: 'too many pending requests' }, /Could not complete the legacy migration check/, false],
  ]) {
    const host = offlineHost(fixture())
    const post = host.postMessage
    const requests = []
    const failure = 'synthetic-private-diagnostic'
    host.locale = locale
    host.postMessage = msg => {
      if (msg.method !== 'migration') return post(msg)
      requests.push(msg)
      if (!error) host.listeners.message({ type: 'bridge.result', reqId: msg.reqId, ok: true,
        result: { report: { ok: false, errors: [failure] } } })
    }
    const dom = new JSDOM(html, { runScripts: 'dangerously', pretendToBeVisual: true, url: 'http://localhost/',
      beforeParse(win) { installPolyfills(win); win.kettu = host } })
    try {
      const doc = dom.window.document
      const notices = () => doc.querySelectorAll('.kg-native-toast.err[role="status"]')
      await waitFor(() => doc.querySelector('.row.provider'), 'providers render without waiting for migration')
      assert.equal(requests.length, 1)
      assert.equal(requests[0].params.force, false)
      if (error) {
        Object.defineProperty(doc, 'hidden', { configurable: true, value: true })
        doc.dispatchEvent(new dom.window.Event('visibilitychange'))
        host.listeners.message({ type: 'bridge.result', reqId: requests[0].reqId, ok: false,
          error: { ...error, message: (error.message || 'conflict') + ': ' + failure } })
        await wait(30)
        assert.equal(notices().length, 0)
        Object.defineProperty(doc, 'hidden', { configurable: true, value: false })
        doc.dispatchEvent(new dom.window.Event('visibilitychange'))
      }
      host.listeners.message({ event: 'migration.done', data: { ok: false, errors: [failure] } })
      await waitFor(() => notices().length, 'migration warning')
      assert.equal(notices().length, 1)
      assert.match(notices()[0].textContent, expected)
      assert.equal(notices()[0].textContent.includes('migration-report.json'), report)
      if (!report) assert.doesNotMatch(notices()[0].textContent, /import incomplete|导入未完成/)
      assert.ok(!doc.body.textContent.includes(failure))
      assert.equal(requests.length, 1, 'never retry automatically')
    } finally { dom.window.close() }
  }
})

test('production view without Kettu reports an error and never boots a fake gateway', async () => {
  const bare = new JSDOM(html, { runScripts: 'dangerously', pretendToBeVisual: true, virtualConsole: new VirtualConsole(),
    beforeParse(win) { installPolyfills(win); delete win.kettu } })
  try {
    await waitFor(() => bare.window.document.querySelector('#kgBootError[role="alert"]'), 'missing bridge alert', 1000)
    assert.match(bare.window.document.querySelector('#kgBootError').textContent, /window\.kettu/)
    assert.equal(bare.window.document.querySelectorAll('.row.provider').length, 0)
    assert.equal(bare.window.__kgBridge.stats().sentTotal, 0)
  } finally { bare.window.close() }
})

test('provider actions and add dialog keep their own focus and release the background', async () => {
  const escape = () => d.dispatchEvent(new w.KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
  if (d.querySelector('#view-providers').hidden) d.querySelector('#nav [data-view="providers"]').click()
  await waitFor(() => d.querySelector('#providers .kg-more'), 'provider actions')
  d.querySelector('#providers .kg-more').click()
  await waitFor(() => d.querySelector('.row-menu [role="menuitem"]'), 'provider menu')
  escape()
  d.querySelector('#addProvider').click()
  const sheet = d.querySelector('#addSheet')
  await waitFor(() => !sheet.hidden && sheet.getAttribute('role') === 'dialog', 'add dialog')
  assert.equal(d.querySelector('#side').inert, true)
  assert.ok(sheet.querySelector('.find').getAttribute('aria-label'))
  const custom = [...sheet.querySelectorAll('.add-tools button')].find((b) => /自定义|Custom/.test(b.textContent))
  custom.click()
  await waitFor(() => !d.querySelector('#modal').hidden, 'custom provider editor')
  escape()
  await waitFor(() => d.querySelector('#modal').hidden, 'back to add dialog')
  assert.equal(sheet.hidden, false)
  assert.equal(d.querySelector('#side').inert, true)
  d.querySelector('#pvBack').click()
  await waitFor(() => sheet.hidden && !d.querySelector('#side').inert && !d.querySelector('.top').inert, 'interactive shell')
  assert.equal(d.activeElement, d.querySelector('#addProvider'))
  assert.equal(errors.length, 0, errors.join('\n'))
})

test('import from other apps: every source logo resolves through the bridge, never a relative icons/ path', async () => {
  if (d.querySelector('#view-providers').hidden) d.querySelector('#nav [data-view="providers"]').click()
  await waitFor(() => d.querySelector('#view-providers').hidden === false, 'providers visible')
  d.getElementById('addProvider').click()
  const sheet = d.querySelector('#addSheet')
  await waitFor(() => !sheet.hidden && sheet.getAttribute('role') === 'dialog', 'add dialog')
  const imp = [...sheet.querySelectorAll('.add-tools button')].find((b) => /导入|Import/.test(b.textContent))
  assert.ok(imp, 'Import button missing from the Add dialog')
  imp.click()
  const sel = '#modal .importapps'
  await waitFor(
    () => d.querySelectorAll(sel + ' .apptab').length === 6 && d.querySelectorAll(sel + ' .appsrc .apphead .applogo').length === 6,
    'import dialog with six sources',
  )
  const expected = [
    'app-alma.png',
    'antigravity-color.svg',
    'app-cc-switch.png',
    'claudecode-color.svg',
    'codex-color.svg',
    'opencode.svg',
  ]
  await waitFor(
    () => expected.every((name) => host.iconCalls.includes(name)),
    'all six import source icons requested through the bridge',
  )
  const logos = [
    ...[...d.querySelectorAll(sel + ' .apptab')].map((tab) => tab.querySelector('img.applogo')),
    ...d.querySelectorAll(sel + ' .appsrc .apphead .applogo'),
  ]
  assert.equal(logos.length, 12, 'one tab logo and one section logo per source')
  for (const img of logos) {
    assert.ok(img, 'missing app logo image')
    const src = img.getAttribute('src') || ''
    assert.match(src, /^(data:|blob:)/, 'app logo must come from the bridge, got: ' + src)
    assert.doesNotMatch(src, /^icons\//, 'app logo still uses a relative icons/ path')
  }
  // Each bridged name is a real asset in the vendored gateway, served at /icons/<name>.
  const iconDir = path.resolve(here, '../../upstream/magpie/internal/gui/assets/icons')
  for (const name of expected) assert.ok(fs.existsSync(path.join(iconDir, name)), 'gateway icon asset missing: ' + name)
  // Close the dialog and the Add sheet; leave Providers as the tests after expect.
  const cancel = [...d.querySelectorAll(sel + ' .bar button')].find((b) => /取消|Cancel/.test(b.textContent))
  assert.ok(cancel, 'Cancel button missing from the import dialog')
  cancel.click()
  await waitFor(() => d.querySelector('#modal').hidden === true, 'import dialog closed')
  d.querySelector('#pvBack').click()
  await waitFor(() => sheet.hidden === true, 'add dialog closed')
  assert.equal(errors.length, 0, errors.join('\n'))
})

// jsdom cannot measure line boxes. Check the sizing/positioning contract on
// the real, populated elements; verify collisions at large text in Chromium.
test('scaled text: masking rows size their flow and the install form follows the cards', async () => {
  d.documentElement.style.setProperty('--ui-scale', '1.5')
  d.querySelector('#nav [data-view="masking"]').click()
  await waitFor(() => countRows('#maskCard .mo-node') > 1, 'masking flow')
  const flow = d.querySelector('#maskCard .mo-flow')
  assert.equal(w.getComputedStyle(flow).minHeight, 'min-content')
  assert.notEqual(w.getComputedStyle(d.querySelector('#maskDemo .md-sub')).whiteSpace, 'nowrap')
  // A throttled webview may not deliver its first intersection or animation
  // frame. Opening and seeking must still show the text without a video.
  d.querySelector('#mdRow').click()
  const demo = d.querySelector('#maskDemo .kg-demo')
  const seek = demo.querySelector('input[type="range"]')
  assert.equal(seek.max, '7')
  assert.match(demo.textContent, /1 \/ 8/)
  for (let i = 1; i <= 7; i++) {
    seek.value = i
    seek.dispatchEvent(new w.Event('input'))
    assert.equal(demo.querySelector('span').textContent, `${i + 1} / 8`)
    assert.doesNotMatch(demo.textContent, /magpie|小鹊|喜鹊/i)
  }
  d.querySelector('#mdRow').click()
  d.querySelector('#nav [data-view="plugins"]').click()
  await waitFor(() => countRows('#view-plugins .lib-tabs button') === 3, 'plugin tabs')
  d.querySelectorAll('#view-plugins .lib-tabs button')[1].click()
  await waitFor(() => d.querySelector('#view-plugins .pm-manual') && countRows('.pm-card') > 0, 'discovery and manual install')
  const form = d.querySelector('#view-plugins .pm-manual')
  assert.equal(w.getComputedStyle(form).position, 'static')
  assert.ok(form.querySelector('input.pm-minput') && form.querySelector('button[type="submit"]'))
  d.documentElement.style.removeProperty('--ui-scale')
})

test('Kettu identity covers chrome, gateway examples, masking and plugin discovery without renaming packages', async () => {
  const unbranded = (...selectors) => {
    for (const sel of selectors) {
      const nodes = [...d.querySelectorAll(sel)]
      assert.ok(nodes.length, sel)
      for (const el of nodes) {
        assert.doesNotMatch([el.textContent, el.title, el.placeholder, el.getAttribute('aria-label')].join(' '), /magpie|小鹊|喜鹊/i, sel)
      }
    }
  }
  assert.equal(d.title, 'Kettu 网关')
  assert.equal(d.querySelector('.brand').textContent, d.title)
  assert.match(d.querySelector('.kg-credit').textContent, /MIT/)
  assert.equal(d.querySelector('.kg-credit').open, false)
  unbranded('#nav', '#shareList .sub', '#portList .sub')
  d.querySelector('#nav [data-view="gateway"]').click()
  await waitFor(() => d.querySelector('#connectNote .cn-key'), 'local connection summary')
  unbranded('#connectNote', '.instance-name')
  const example = d.querySelector('#connectNote .cn-key').textContent
  d.querySelector('#foldConnect').click()
  await waitFor(() => !d.querySelector('#connect').hidden && d.querySelector('#connect .snip'), 'connection snippets')
  unbranded('#connect')
  assert.ok(example && d.querySelector('#connect .snip').textContent.includes(example))
  d.querySelector('#nav [data-view="plugins"]').click()
  await waitFor(() => countRows('#view-plugins .lib-tabs button') === 3, 'plugin tabs')
  const tabs = d.querySelectorAll('#view-plugins .lib-tabs button')
  tabs[1].click()
  await waitFor(() => countRows('#view-plugins .pm-card') > 0, 'plugin cards')
  unbranded('.pm-card', '.pm-card [title]')
  assert.ok(d.querySelector('.pm-card[data-pkg^="@magpie-community/"]'), 'retain canonical install target')
  tabs[2].click()
  await waitFor(() => countRows('#view-plugins .pm-row') > 0, 'installed plugins')
  unbranded('.pm-row', '.pm-row [title]')
  assert.equal(errors.length, 0, errors.join('\n'))
})

test('a host language change updates cached usage, embedded settings and navigation in place', async () => {
  const go = (page) => d.querySelector(`#nav [data-view="${page}"]`).click()
  const locale = (lang) => {
    w.__kgLocale = lang
    w.__kgAppEvents.locale(lang)
  }
  const url = w.location.href
  go('usage')
  await waitFor(() => d.querySelector('.kg-timeline summary')?.textContent.includes('Token 趋势'), 'Chinese overview')
  const timeline = d.querySelector('.kg-timeline')
  timeline.open = true
  await waitFor(() => countRows('.kg-timeline tbody tr') > 0, 'per-period token counts')
  assert.equal(countRows('.kg-timeline tbody tr'), countRows('#chart .bar'))
  locale('en')
  assert.equal(d.title, 'Kettu Gateway')
  assert.equal(d.querySelector('#nav').getAttribute('aria-label'), 'Gateway navigation')
  assert.match(timeline.textContent, /Token activity/)
  assert.match(timeline.textContent, /Input tokens/)
  go('gateway')
  await waitFor(() => d.querySelector('#portList .name')?.textContent === 'Gateway port' && d.querySelector('#gateway')?.textContent.includes('Gateway'), 'English gateway and port row')
  go('plugins')
  await waitFor(() => d.querySelector('#view-plugins .lib-tabs')?.textContent.includes('Discover'), 'English plugin tabs')
  go('masking')
  await waitFor(() => d.querySelector('#shareList')?.textContent.includes('Hide accounts'), 'English masking settings')
  locale('zh')
  assert.match(d.querySelector('#shareList').textContent, /账号打码/)
  assert.equal(d.title, 'Kettu 网关')
  assert.equal(w.location.href, url)
  assert.equal(errors.length, 0, errors.join('\n'))
})

const go = (page) => d.querySelector(`#nav [data-view="${page}"]`).click()
const hiddenDeep = (el) => {
  for (let n = el; n; n = n.parentElement) {
    if (n.hidden) return true
    if (w.getComputedStyle(n).display === 'none') return true
  }
  return false
}
const deadControls = (root = d) => [...root.querySelectorAll('button, a, summary')]
  .filter((b) => !hiddenDeep(b) && /设置\s*›|Settings\s*›|隐私与安全|网络与共享|统计数据接收方/.test(b.textContent || ''))
  .map((b) => b.textContent.trim())

test('dead Settings links, statistics receiver, duplicate LAN and dead gateway rows are gone; key management shows on Gateway', async () => {
  go('gateway')
  await waitFor(() => d.querySelector('#gatewayKeysBlock .gw-key-default') && countRows('#gatewayKeys .gw-keys > .acc') >= 2, 'gateway key management')
  // One LAN control only: the embedded row (#lanList); the duplicate top
  // card and the hidden keys-off note are not in the DOM at all.
  assert.equal(d.querySelector('#gatewayLan'), null, 'duplicate top LAN card removed')
  assert.equal(d.querySelector('#gatewayKeysOff'), null, 'old keys-off note removed')
  assert.equal(d.querySelector('#gatewayKeysBlock').hidden, false, 'key management is always visible')
  assert.equal(d.querySelectorAll('#view-gateway #lanList .segs').length, 1, 'one LAN switch in the embedded settings')
  const gwText = textOf('gateway')
  assert.match(gwText, /密钥管理/)
  assert.match(gwText, /默认密钥/)
  assert.match(gwText, /本机回环/)
  assert.match(gwText, /kettu/)
  assert.match(gwText, /新建密钥/)
  assert.doesNotMatch(gwText, /设置\s*›|隐私与安全|网络与共享|端口、允许的地址和模型 id/)
  assert.equal(d.querySelector('#gwOwn').children.length, 0, 'dead Settings › Network row removed from #gwOwn')
  // Existing keys from the gateway list are rendered next to the default row.
  assert.ok([...d.querySelectorAll('#gatewayKeys .gw-keys > .acc')].some((r) => r.textContent.includes('Claude Code')))
  assert.ok(d.querySelector('#gatewayKeysBlock .gw-key-default').textContent.includes('kettu'))
  // Empty embedded lists stay empty; the CSS rule folds their border lines.
  assert.equal(d.querySelector('#allowList').children.length, 0)
  assert.ok(html.includes('.kg-embed .list:empty{display:none}'))

  // Sweep all seven pages for visible dead settings controls or breadcrumbs.
  for (const page of VIEWS) {
    go(page)
    await waitFor(() => d.querySelector('#view-' + page).hidden === false, 'show ' + page)
    assert.deepEqual(deadControls(d.querySelector('#view-' + page)), [], 'dead Settings controls on ' + page)
  }
  assert.equal(d.querySelectorAll('#view-masking .kg-source').length, 0, 'statistics recipient details removed')
  const maskText = textOf('masking')
  assert.doesNotMatch(maskText, /统计数据接收方|隐私与安全/)
  // Built-in plugin rows link to their real pages only, no Settings links.
  go('plugins')
  await waitFor(() => countRows('#view-plugins .lib-tabs button') === 3, 'plugin tabs')
  ;[...d.querySelectorAll('#view-plugins .lib-tabs button')].find((b) => /内置|Built-in/.test(b.textContent))?.click()
  await waitFor(() => d.querySelector('#builtinList .feat-row'), 'plugins built-ins')
  const feat = [...d.querySelectorAll('#builtinList .feat-go')].map((e) => e.textContent.trim())
  assert.ok(feat.length >= 2, 'built-in page links remain: ' + feat.join(','))
  assert.ok(feat.every((t) => t && !/设置|Settings/.test(t)), 'no Settings link in built-in rows: ' + feat.join(','))
  assert.ok(feat.some((t) => t.includes('网关')), 'gateway built-in still links to its page')
  assert.equal(errors.length, 0, errors.join('\n'))
})

test('key management: create shows plaintext once, copy uses the host clipboard, Show reveals on demand', async () => {
  go('gateway')
  await waitFor(() => d.querySelector('#gatewayKeysBlock .gw-key-default'), 'gateway key block')
  d.querySelector('#addGatewayKey').click()
  await waitFor(() => d.querySelector('#gatewayKeys .adding input'), 'add key form')
  const inputs = [...d.querySelectorAll('#gatewayKeys .adding input')]
  const nameInput = inputs.find((i) => !i.hidden)
  assert.ok(nameInput, 'name/remark input visible')
  assert.ok(inputs.some((i) => i.hidden), 'optional own-key field hidden; key is generated')
  nameInput.value = 'Laptop'
  nameInput.dispatchEvent(new w.Event('input', { bubbles: true }))
  d.querySelector('#gatewayKeys .adding button.primary').click()
  await waitFor(() => d.querySelector('#gatewayKeys .gw-key-reveal .gw-key-secret'), 'created key reveal')
  // The real gateway persists the key, so later caller-keys refreshes list it.
  if (!golden['caller-keys'].keys.some((k) => k.id === createdKey.id)) golden['caller-keys'].keys.push(createdKey)
  assert.equal(d.querySelector('#gatewayKeys .gw-key-reveal .gw-key-secret').textContent, 'sk-magpie-key-created-once-123456')
  assert.ok([...d.querySelectorAll('#gatewayKeys .gw-keys > .acc')].some((r) => r.textContent.includes('Laptop')), 'created key listed')
  const revealText = d.querySelector('#gatewayKeys .gw-key-reveal').textContent
  assert.match(revealText, /密钥已创建/)
  assert.match(revealText, /只显示这一次/)
  // Copy from the reveal panel goes through /api/copy -> kettu.openExternal.
  const before = host.calls.length
  const copy = [...d.querySelector('#gatewayKeys .gw-key-reveal').querySelectorAll('button')].find((b) => /复制|Copy/.test(b.textContent))
  assert.ok(copy, 'copy key button exists')
  copy.click()
  await waitFor(() => host.calls.slice(before).includes('kettu.openExternal'), 'host clipboard copy')
  // Dismiss the reveal; the plaintext is no longer in the page.
  ;[...d.querySelector('#gatewayKeys .gw-key-reveal').querySelectorAll('button')].find((b) => /隐藏|Hide/.test(b.textContent)).click()
  await waitFor(() => !d.querySelector('#gatewayKeys .gw-key-reveal'), 'reveal dismissed')
  assert.equal(d.querySelector('#gatewayKeys').textContent.includes('sk-magpie-key-created-once-123456'), false)

  // Explicit Show on the created row asks copy-key once and displays it.
  const row = [...d.querySelectorAll('#gatewayKeys .gw-keys > .acc')].find((r) => r.textContent.includes('Laptop'))
  const show = [...row.querySelectorAll('button')].find((b) => /显示密钥|Show key/.test(b.textContent))
  assert.ok(show, 'explicit Show button on key row')
  show.click()
  await waitFor(() => d.querySelector('#gatewayKeys .gw-key-reveal .gw-key-secret'), 'explicit Show reveal')
  assert.equal(d.querySelector('#gatewayKeys .gw-key-reveal .gw-key-secret').textContent, 'sk-magpie-key-created-once-123456')
  assert.ok(host.requests.some((r) => r.path === '/api/caller-keys/copy-key' && r.http === 'POST' && String(r.body || '').includes('"key":"key-new"')))
  ;[...d.querySelector('#gatewayKeys .gw-key-reveal').querySelectorAll('button')].find((b) => /隐藏|Hide/.test(b.textContent)).click()
  await waitFor(() => !d.querySelector('#gatewayKeys .gw-key-reveal'), 'reveal hidden again')
  assert.equal(errors.length, 0, errors.join('\n'))
})

test('gateway: the embedded LAN switch is the only LAN control and saves through /api/settings/lan', async () => {
  go('gateway')
  await waitFor(() => d.querySelector('#gatewayKeysBlock .gw-key-default') && d.querySelector('#lanList .segs'), 'gateway LAN row')
  const before = host.requests.length
  const savedLan = golden['settings/lan']
  golden['settings/lan'] = { ...golden.settings, lan: true, lanURLs: ['http://192.168.1.5:18425'], publicURL: '', publicKind: '', onNetwork: false }
  try {
    const on = [...d.querySelectorAll('#view-gateway #lanList .segs button')].find((b) => /开启|On/.test(b.textContent.trim()))
    assert.ok(on, 'LAN switch On option exists')
    on.click()
    await waitFor(() => host.requests.slice(before).some((r) => r.path === '/api/settings/lan' && r.http === 'POST' && String(r.body || '').includes('"on":true')), 'LAN setting saved')
    await wait(300)
    assert.equal(d.querySelector('#gatewayLan'), null, 'no duplicate top LAN card after enabling LAN sharing')
    const lanSwitchButtons = [...d.querySelectorAll('#view-gateway #lanList .segs button')].filter((b) => /^(开启|关闭|On|Off)$/.test(b.textContent.trim()))
    assert.equal(lanSwitchButtons.length, 2, 'exactly one Off/On LAN switch after redraw')
    assert.equal(d.querySelectorAll('#view-gateway #lanList').length, 1)
  } finally {
    if (savedLan === undefined) delete golden['settings/lan']
    else golden['settings/lan'] = savedLan
  }
  assert.equal(errors.length, 0, errors.join('\n'))
})

test('masking: local model lookup starts Off and turning it On triggers the API; masking off/on leaves no Settings link', async () => {
  go('masking')
  await waitFor(() => d.querySelector('#privacyModelRow .segs button'), 'local model lookup controls')
  const pmOn = [...d.querySelectorAll('#privacyModelRow .segs button')].find((b) => /开启|On/.test(b.textContent.trim()))
  assert.ok(pmOn && !pmOn.classList.contains('on'), 'local model lookup renders off by default')
  assert.equal(d.querySelector('#privacyModelRow .segs button.on').textContent.trim(), '关闭')
  const before = host.requests.length
  pmOn.click()
  await waitFor(() => host.requests.slice(before).some((r) => r.path === '/api/privacy-model' && r.http === 'POST' && String(r.body || '').includes('"do":"on"')), 'local model On POST')

  // The cards have no Settings › Privacy & Security link before toggling.
  assert.deepEqual(deadControls(d.querySelector('#view-masking')), [])

  // Force the "no requests yet" card by toggling masking off on a zero summary,
  // then turn it back on; neither state may show or recreate a Settings link.
  const savedSummary = golden['masking-summary']
  golden['masking-summary'] = { n: 0, distinct: 0, requests: 0, days: [], agents: [], providers: [], checked: [] }
  try {
    golden.settings.maskingOff = true
    const master = d.querySelector('#maskMasterRow .segs')
    const off = [...master.querySelectorAll('button')].find((b) => /关闭|Off/.test(b.textContent.trim()))
    off.click()
    await waitFor(() => /请求按原样发给厂商/.test(d.querySelector('#maskCard').textContent) && /打开脱敏/.test(d.querySelector('#maskCard').textContent), 'maskOffCard')
    assert.deepEqual(deadControls(d.querySelector('#view-masking')), [], 'maskOffCard must not carry a Settings link')
    assert.doesNotMatch(d.querySelector('#maskCard').textContent, /设置|Settings/)
    golden.settings.maskingOff = false
    const turnOn = [...d.querySelector('#maskCard').querySelectorAll('button')].find((b) => /打开脱敏|Turn on masking/.test(b.textContent))
    turnOn.click()
    await waitFor(() => !/请求按原样发给厂商/.test(d.querySelector('#maskCard').textContent), 'masking back on')
    await wait(300)
    assert.deepEqual(deadControls(d.querySelector('#view-masking')), [], 'masking back on keeps no Settings link')
    // With a zero summary and masking on, maskNone's short sentence has no link either.
    const cardText = d.querySelector('#maskCard').textContent
    assert.doesNotMatch(cardText, /设置\s*›|隐私与安全|Settings\s*›/)
  } finally {
    golden['masking-summary'] = savedSummary
    golden.settings.maskingOff = false
  }
  assert.equal(errors.length, 0, errors.join('\n'))
})

// Tier 3 (0.3.0): a native-capable bridge (the Go gateway with the new
// bridge.lan / bridge.chooseFolder / bridge.save* methods) on a fresh page.
test('Tier 3 native host: real LAN addresses on Gateway, folder picker on Plugins, native saves and the masking import', async () => {
  const data = fixture()
  data.settings.lan = false
  data.settings.lanURLs = []
  data.providers.gateway.lan = false
  data.providers.gateway.lanURLs = []
  data['privacy-model'] = golden['privacy-model']
  // The in-process gateway route the Plugins page's browse button posts to
  // (the Go bridge answers POST /api/plugins/choose with the native picker).
  data['plugins/choose'] = { dir: 'C:\\plugins\\demo-plugin' }
  const savedPaths = []
  const lanNet = {
    hostname: 'kettu-pc', primary: '192.168.1.50', primaryUrl: 'http://192.168.1.50:18425', gatewayPort: 18425, lanEnabled: false,
    interfaces: [{ name: 'Ethernet', addresses: ['192.168.1.50'] }, { name: 'Tailscale', addresses: ['100.64.0.9'] }],
    addresses: [
      { address: '192.168.1.50', url: 'http://192.168.1.50:18425', kind: 'local', interface: 'Ethernet' },
      { address: '100.64.0.9', url: 'http://100.64.0.9:18425', kind: 'local', interface: 'Tailscale' },
    ],
  }
  const native = {
    'kettu.lan': () => lanNet,
    'kettu.syncRegisteredProvider': () => ({ synced: true }),
    'kettu.capabilities': () => ({ tier: 3, platform: 'win32', folderPicker: true, saveDialog: true, openFileDialog: true, saveFile: true, readFile: true }),
    'kettu.chooseFolder': (p) => ({ path: p.defaultPath || 'C:\\plugins\\demo-plugin', canceled: false }),
    'kettu.saveWords': (p) => {
      const path = 'C:\\Users\\me\\Downloads\\' + p.defaultName
      savedPaths.push(path)
      const win = ndom.window
      Object.defineProperty(win.document, 'hidden', { configurable: true, value: true })
      win.document.dispatchEvent(new win.Event('visibilitychange'))
      return { ok: true, path, bytes: p.text.length }
    },
    'kettu.readFile': (p) => ({ ok: true, path: p.path, text: 'imported-word\n' }),
    'kettu.openDialog': () => ({ path: 'C:\\in\\list.txt', canceled: false }),
  }
  const nhost = offlineHost(data, 60, native)
  const ndom = new JSDOM(html, { runScripts: 'dangerously', pretendToBeVisual: true, url: 'http://localhost/',
    beforeParse(win) { installPolyfills(win); win.kettu = nhost } })
  try {
    const nw = ndom.window, nd = nw.document
    await waitFor(() => nd.querySelectorAll('#view-providers .row.provider').length >= 5 && nd.querySelector('#kgGatewaySettings'), 'native page boot')
    await wait(500)
    // --- Gateway: the native LAN row lists real addresses, even while LAN sharing is off.
    nd.querySelector('#nav [data-view="gateway"]').click()
    await waitFor(() => nd.querySelector('#lanList .segs'), 'gateway LAN row')
    await waitFor(() => nd.querySelector('#kgNativeLanRow .kg-lan-addr'), 'native LAN row')
    const lanRow = nd.querySelector('#kgNativeLanRow')
    assert.match(lanRow.textContent, /192\.168\.1\.50/)
    assert.match(lanRow.textContent, /100\.64\.0\.9/)
    assert.match(lanRow.textContent, /以太网|Ethernet/)
    assert.match(lanRow.textContent, /kettu-pc/)
    assert.equal(lanRow.dataset.addresses, '2')
    // The live URLs are merged into the gateway settings snapshot so the
    // embedded LAN list can offer them (when sharing is on they fill the
    // address picker; here sharing is off, so the stored snapshot keeps the
    // live list).
    assert.ok(nhost.nativeCalls.some((c) => c.method === 'kettu.lan'), 'bridge.lan was called')

    const protocols = nd.querySelector('#kgProtocol')
    const sync = nd.querySelector('#kgSyncProvider')
    assert.match(sync.textContent, /同步注册到 Kettu/)
    assert.deepEqual(Array.from(protocols.options, o => o.value), ['anthropic', 'chat', 'responses', 'gemini'])
    for (const protocol of ['anthropic', 'chat', 'responses', 'gemini']) {
      protocols.value = protocol
      sync.click()
      assert.equal(sync.disabled, true)
      await waitFor(() => !sync.disabled, 'sync ready')
      assert.equal(nhost.nativeCalls.filter(c => c.method === 'kettu.syncRegisteredProvider').at(-1).params.protocol, protocol)
    }
    // --- Plugins: the upstream .pm-browse button is shown again and the
    // native folder picker fills the install field with the returned path.
    // /api/plugins reports picker:true (the native gateway has a picker).
    data.plugins.picker = true
    nd.querySelector('#nav [data-view="plugins"]').click()
    await waitFor(() => countRows('#view-plugins .lib-tabs button', nd) === 3, 'plugin tabs')
    nd.querySelectorAll('#view-plugins .lib-tabs button')[1].click()
    await waitFor(() => nd.querySelector('#view-plugins .pm-manual .pm-browse') && countRows('#view-plugins .pm-card', nd) > 0, 'discovery + native browse button')
    const browseBtn = nd.querySelector('#view-plugins .pm-browse')
    await wait(120)
    assert.equal(countRows('#view-plugins .pm-manual .pm-browse', nd), 1)
    assert.ok(!browseBtn.hidden, 'pm-browse present')
    browseBtn.click()
    await waitFor(() => nd.querySelector('#view-plugins .pm-minput')?.value === 'C:\\plugins\\demo-plugin', 'picked folder in install field')
    assert.ok(nhost.requests.some((r) => r.path === '/api/plugins/choose' && r.http === 'POST'), 'browse button posts to /api/plugins/choose')

    // --- Masking: Export › Save as a file now asks the native Save dialog and
    // writes the words within the same native operation.
    nd.querySelector('#nav [data-view="masking"]').click()
    await waitFor(() => nd.querySelector('#view-masking #redactList .word-export, #view-masking .word-export'), 'masking word export')
    const exp = nd.querySelector('#view-masking .word-export')
    assert.ok(exp, 'masking word export button present')
    exp.click()
    await waitFor(() => nd.querySelector('.pop.proto-menu .pm-item'), 'export menu')
    const menuText = nd.querySelector('.pop.proto-menu')?.textContent || ''
    const saveAs = [...nd.querySelectorAll('.pop.proto-menu .pm-item')].find((b) => /存为文件|Save as a file/.test(b.textContent))
    assert.ok(saveAs, 'Save as a file item present: ' + menuText.slice(0, 120))
    const before = nhost.requests.length
    saveAs.click()
    await waitFor(() => savedPaths.length, 'native saveWords called')
    assert.equal(nd.hidden, true)
    Object.defineProperty(nd, 'hidden', { configurable: true, value: false })
    nd.dispatchEvent(new nw.Event('visibilitychange'))
    await wait(100)
    const call = nhost.nativeCalls.find((c) => c.method === 'kettu.saveWords')
    assert.equal(savedPaths[0], 'C:\\Users\\me\\Downloads\\magpie-masked-words.txt')
    assert.equal(call.params.path, undefined)
    assert.equal(call.params.overwrite, undefined)
    assert.ok(typeof call.params.text === 'string' && call.params.text.trim().length > 0, 'word list text written: ' + JSON.stringify(call.params.text))
    assert.ok(call.params.text.endsWith('\n'), 'one word per line')
    assert.equal(nhost.nativeCalls.filter(c => c.method === 'kettu.saveWords').length, 1)
    assert.ok(!nhost.nativeCalls.some(c => ['kettu.saveDialog', 'kettu.saveFile'].includes(c.method)), 'no delayed path round trip')
    assert.ok(!nhost.requests.slice(before).some((r) => r.path === '/api/masking/words/export'), 'the gateway Downloads export is not used when the native dialog works')

    const choose = nd.querySelector('#view-masking .word-import-file')
    const area = choose.closest('.word-import').querySelector('textarea')
    area.value = 'existing'
    native['kettu.readFile'] = () => { throw new Error('fixture error') }
    await choose.onclick()
    assert.match(nd.querySelector('#status').textContent, /读取脱敏词表失败/)
    native['kettu.openDialog'] = () => ({ path: '', canceled: true })
    await choose.onclick()
    assert.match(nd.querySelector('#status').textContent, /已取消导入/)
    delete native['kettu.openDialog']
    let fallback = 0
    choose.closest('.word-import').querySelector('input[type=file]').click = () => { fallback++ }
    await choose.onclick()
    assert.match(nd.querySelector('#status').textContent, /原生对话框不可用/)
    assert.equal(fallback, 1)
    assert.equal(area.value, 'existing')

    nd.querySelector('#nav [data-view="usage"]').click()
    await waitFor(() => nd.querySelector('#ledExport')?.onclick, 'CSV handler')
    const exportCSV = () => nd.querySelector('#ledExport').onclick()
    const downloads = () => nhost.requests.filter(r => r.path === '/api/usage/requests/export').length
    native['kettu.saveExport'] = () => ({ canceled: true })
    await exportCSV()
    native['kettu.saveExport'] = () => { throw new Error('disk error') }
    await exportCSV()
    assert.match(nd.querySelector('#status').textContent, /文件保存失败/)
    assert.equal(downloads(), 0)
    delete native['kettu.saveExport']
    await exportCSV()
    assert.equal(downloads(), 1)

  } finally {
    ndom.window.close()
  }
})


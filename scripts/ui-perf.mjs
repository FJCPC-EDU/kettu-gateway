// node scripts/ui-perf.mjs [--ref=ab1cb066] [--runs=3] [--profile] [--ime]
// Default: click/committed input to two browser frames, first matching content
// separately, 16s foreground + 16s hidden. --profile samples CPU and CDP
// layout counters instead and shortens both idle windows to 1s.
// Node >=22, Edge or CHROME_PATH. A fresh browser profile per run. No dev
// server, Kettu, gateway or network; CDP answers the page's actual envelopes.
import assert from 'node:assert/strict'
import { spawn, execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, writeFileSync, rmSync, existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { setTimeout as wait } from 'node:timers/promises'
import { fixture, offlineHost } from './ui-perf-fixture.mjs'

const arg = name => process.argv.find(a => a.startsWith('--' + name + '='))?.split('=')[1]
const browser = process.env.CHROME_PATH || 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe'
const path = 'plugin/sh.kettu/ui/index.html'
const ref = arg('ref')
const html = ref ? execFileSync('git', ['show', `${ref}:${path}`], { maxBuffer: 6e6 }) : readFileSync(path)
const runs = Number(arg('runs') || 3)
const profile = process.argv.includes('--profile')
const presets = 1200, listings = 400
const viewport = { width: 1366, height: 820, deviceScaleFactor: 1, mobile: false }
const p95 = xs => xs.slice().sort((a, b) => a - b)[Math.ceil(xs.length * .95) - 1]
const round = n => +n.toFixed(1)

// Runs in the test tab only, before the single production script.
function observe() {
  const probe = window.probe = { timers: 0, writes: 0, long: [], errors: [] }
  window.kettu = {
    view: 'console', params: {}, locale: 'zh-CN', theme: { mode: 'dark', tokens: {} },
    postMessage(m) {
      if (m.method === 'uiState.get') probe.hydrate = { id: m.reqId, start: performance.now() }
      window.offline(JSON.stringify(m))
    },
    onMessage(cb) {
      probe.receive = msg => {
        if (probe.hydrate?.id === msg.reqId) probe.hydrate.ms = performance.now() - probe.hydrate.start
        cb(msg)
      }
    },
    onTheme() {}, onLocale() {},
  }
  for (const key of ['setTimeout', 'setInterval']) {
    const run = window[key]
    window[key] = (fn, ms, ...args) => run(() => { ++probe.timers; fn(...args) }, ms)
  }
  new PerformanceObserver(list => {
    for (const e of list.getEntries()) probe.long.push([+e.startTime.toFixed(0), e.duration])
  }).observe({ type: 'longtask', buffered: true })
  addEventListener('error', e => probe.errors.push(e.message))
  addEventListener('unhandledrejection', e => probe.errors.push(String(e.reason)))
  const frame = () => new Promise(r => requestAnimationFrame(r))
  probe.paint = async () => { await frame(); await frame(); return performance.now() }
  const monitor = new MutationObserver(records => { probe.writes += records.length })
  addEventListener('DOMContentLoaded', async () => {
    monitor.observe(document.documentElement, { attributes: true, childList: true, subtree: true, characterData: true })
    while (document.querySelectorAll('#view-providers .row.provider').length < 5) await frame()
    probe.cold = await probe.paint()
  })
  probe.click = async selector => {
    const el = document.querySelector(selector)
    if (!el) throw Error('missing ' + selector)
    const t = probe.lastClick = performance.now()
    el.click()
    const sync = performance.now() - t
    return [sync, (await probe.paint()) - t]
  }
  addEventListener('input', () => {
    const t = performance.now()
    probe.input = probe.paint().then(end => end - t)
  }, true)
}

async function run() {
  const root = mkdtempSync(join(tmpdir(), 'kg-ui-perf-'))
  const page = join(root, 'index.html')
  writeFileSync(page, html)
  const url = pathToFileURL(page).href
  const host = offlineHost(fixture(presets, listings), 1200)
  const proc = spawn(browser, ['--headless=new', '--no-first-run', '--no-default-browser-check', '--disable-background-networking', '--disable-extensions', '--disable-sync', '--user-data-dir=' + root, '--remote-debugging-port=0', 'about:blank'], { stdio: 'ignore', windowsHide: true })
  const exited = new Promise(resolve => proc.once('exit', resolve))
  let ws, send
  try {
    const port = join(root, 'DevToolsActivePort')
    for (let i = 0; i < 200 && !existsSync(port) && proc.exitCode === null; ++i) await wait(50)
    const [number, endpoint] = readFileSync(port, 'utf8').trim().split(/\r?\n/)
    ws = new WebSocket('ws://127.0.0.1:' + number + endpoint)
    await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject })
    let seq = 0, sessionId
    const pending = new Map(), network = []
    send = (method, params = {}) => new Promise((resolve, reject) => {
      const id = ++seq
      const timer = setTimeout(() => reject(Error('CDP timeout: ' + method)), 15000)
      pending.set(id, msg => { clearTimeout(timer); if (msg.error) reject(Error(msg.error.message)); else resolve(msg.result) })
      ws.send(JSON.stringify({ id, method, params, sessionId: /^(?:Target|Browser)\./.test(method) ? undefined : sessionId }))
    })
    ws.onmessage = ({ data }) => {
      const msg = JSON.parse(data)
      if (msg.id) { pending.get(msg.id)?.(msg); pending.delete(msg.id) }
      if (msg.method === 'Runtime.bindingCalled') host.postMessage(JSON.parse(msg.params.payload))
      if (msg.method === 'Network.requestWillBeSent' && /^https?:/.test(msg.params.request.url)) network.push(msg.params.type)
    }
    const version = (await send('Browser.getVersion')).product
    const { targetId } = (await send('Target.getTargets')).targetInfos.find(t => t.type === 'page' && t.url === 'about:blank')
    ;({ sessionId } = await send('Target.attachToTarget', { targetId, flatten: true }))
    const js = async expression => {
      const r = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true })
      if (r.exceptionDetails) throw Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text)
      return r.result.value
    }
    const until = async expr => {
      for (let i = 0; i < 120; ++i) { if (await js(expr)) return; await wait(30) }
      const state = await js(`[window.probe?.errors,document.getElementById('kgBootError')?.textContent,
        document.getElementById('status')?.textContent,document.querySelector('#nav [aria-current=page]')?.dataset.view,
        document.querySelector('.lib-tabs .opt.on')?.dataset.seg, window.__kgBridge?.stats()?.queued,
        window.probe?.hydrate, window.__kgBridge?.storage.getItem('magpie.pluginTab')]`)
      throw Error(`Not ready: ${expr}: ` + JSON.stringify({ state, failures, requests: host.calls.slice(-14) }))
    }
    const failures = []
    host.onMessage(msg => {
      if (ws.readyState === 1) js(`probe.receive(${JSON.stringify(msg)})`).catch(e => failures.push(e.message))
    })
    await send('Network.enable')
    await send('Network.setBlockedURLs', { urls: ['http://*', 'https://*'] })
    await send('Emulation.setDeviceMetricsOverride', viewport)
    await send('Page.enable')
    await send('Runtime.enable')
    await send('Runtime.addBinding', { name: 'offline' })
    await send('Page.addScriptToEvaluateOnNewDocument', { source: `(${observe})()` })
    if (profile) { await send('Performance.enable'); await send('Profiler.enable'); await send('Profiler.start') }
    await send('Page.navigate', { url })
    await until('window.probe?.cold')
    const stats = async () => {
      await send('HeapProfiler.collectGarbage')
      return { dom: await js('document.getElementsByTagName("*").length'), heapMiB: round((await send('Runtime.getHeapUsage')).usedSize / 2 ** 20), rpc: host.calls.length }
    }
    const start = { version, bytes: html.length, presets, listings, cold: round(await js('probe.cold')), hydration: round(await js('probe.hydrate.ms')) }
    await wait(650)
    start.ready = await stats()
    start.requests = host.calls.slice()
    const metrics = async () => Object.fromEntries((await send('Performance.getMetrics')).metrics.map(m => [m.name, m.value]))
    const clicks = [], content = {}
    const ready = {
      routing: '#rt .rt-stage', groups: '#view-groups .rt-group',
      gateway: '#kgGatewaySettings #lanList .row', usage: '#stats .kpi:not(.loading-kpi)',
      masking: '#view-masking .msk-row', plugins: '#builtinList .feat-row, #view-plugins .pm-card:not(.ghost)',
      providers: '#view-providers .row.provider', add: '#addSheet [data-pick="中文模型供应商 0"]',
      discover: '#view-plugins .pm-card:not(.ghost)',
    }
    const click = async (id, selector) => {
      const before = profile && await metrics()
      const [sync, paint] = await js(`probe.click(${JSON.stringify(selector)})`)
      clicks.push([id, round(sync), round(paint)])
      if (profile) {
        const after = await metrics()
        const fields = ['LayoutCount', 'RecalcStyleCount', 'LayoutDuration', 'RecalcStyleDuration', 'V8CompileDuration', 'ScriptDuration', 'TaskDuration']
        console.log(id, fields.map(k => k + ':' + round((after[k] - before[k]) * (k.endsWith('Duration') ? 1000 : 1))).join(' '))
      }
      // Keep actual first-use data arrival separate from immediate feedback.
      if (ready[id] && !content[id]) {
        await until(`!!document.querySelector(${JSON.stringify(ready[id])})`)
        content[id] = round(await js('performance.now()-probe.lastClick'))
      }
    }
    for (let n = 0; n < 2; n++) for (const id of ['routing', 'groups', 'gateway', 'usage', 'masking', 'plugins', 'providers']) {
      await click(id, `#nav [data-view="${id}"]`)
      await until(`document.querySelector('#view-${id}')?.hidden === false`)
      await wait(230)
    }
    const nav = await stats()
    await click('add', '#addProvider')
    await until('document.querySelector("#addSheet .tile")')
    await wait(350)
    const add = await stats()
    if (profile) console.log('catalog', await js(`({
      tiles:document.querySelectorAll('.tiles .tile').length,
      mask:document.querySelectorAll('.tiles .tile .mask').length,
      generic:document.querySelectorAll('.tiles .tile .generic').length,
      grid:document.querySelector('.tiles .grid:last-child .tile')?.style.gridArea,
    })`))
    const scroll = await js(`(async()=>{
      const el=document.querySelector('#addSheet[role=dialog]') || document.querySelector('#view-providers')
      const max=el.scrollHeight-el.clientHeight, frames=[]
      for(let i=1;i<=24;i++) {
        const t=performance.now(); el.scrollTop=max*i/24
        await new Promise(requestAnimationFrame); frames.push(+(performance.now()-t).toFixed(1))
      }
      await probe.paint()
      const end=el.scrollTop, tile=document.querySelector('[data-pick="中文模型供应商 1199"]'), last=tile?.getBoundingClientRect()
      const reached=last && tile.textContent.includes('中文模型供应商 1199') && tile.title.includes('vendor-1199.invalid') &&
        last.top>=el.getBoundingClientRect().top && last.bottom<=el.getBoundingClientRect().bottom+1
      el.scrollTop=0; await probe.paint(); return {max,end,frames,reached}
    })()`)
    assert.ok(scroll.end > 0 && scroll.reached, 'last result must be reachable by scrolling')
    async function search(selector, word) {
      const times = []
      await js(`document.querySelector('${selector}').focus()`)
      if (process.argv.includes('--ime')) {
        // Browser composition, not a simulated keydown. The first insertText
        // below commits the Chinese character, replacing this pre-edit text.
        await send('Input.imeSetComposition', { text: 'zhong', selectionStart: 5, selectionEnd: 5 })
        await js('probe.paint()')
        assert.equal(await js('document.activeElement.value'), 'zhong')
        if (selector.includes('add-tools')) assert.ok(await js(`!!document.querySelector('#addSheet .tile[data-pick="中文模型供应商 0"]')`))
      }
      const writes = await js('probe.writes')
      for (const char of word) {
        await send('Input.insertText', { text: char })
        times.push(round(await js('probe.input')))
      }
      await wait(130)
      assert.equal(await js(`document.querySelector('${selector}').value`), word)
      return { times, writes: (await js('probe.writes')) - writes, ...await stats() }
    }
    const find = await search('.add-tools input.find', '中文模型供应商 1199')
    await until(`document.querySelector('#addSheet .tiles').textContent.includes('中文模型供应商 1199')`)
    await click('back', '#pvBack')
    await click('plugins', '#nav [data-view="plugins"]')
    await click('discover', '#view-plugins .lib-tabs [data-seg="discover"]')
    await until(`!document.querySelector('.pm-find').hidden`)
    await wait(700)
    const plugin = await search('.pm-find input', '中文模型插件 399')
    await until(`document.querySelector('.pm-body').textContent.includes('中文模型插件 399')`)
    await click('providers', '#nav [data-view="providers"]')
    await wait(1000)
    if (profile) {
      const { profile: cpu } = await send('Profiler.stop')
      console.log('CPU samples', cpu.nodes.sort((a, b) => b.hitCount - a.hitCount).slice(0, 16).map(({ hitCount: n, callFrame: f }) => [n, f.functionName, f.lineNumber + 1, f.columnNumber]))
    }
    const idle = async (event = '') => {
      const before = host.calls.length
      await js('probe.timers=probe.writes=0;' + event)
      await wait(profile ? 1000 : 16000)
      return { rpc: host.calls.slice(before), ...await js('({timers:probe.timers,writes:probe.writes})') }
    }
    const quiet = await idle()
    const cover = await send('Target.createTarget', { url: 'about:blank' })
    await send('Target.activateTarget', { targetId: cover.targetId })
    await wait(70)
    const nativeHidden = await js('document.hidden')
    if (!nativeHidden) await js('Object.defineProperty(document,"hidden",{configurable:true,value:true});document.dispatchEvent(new Event("visibilitychange"))')
    const burst = `for(let i=0;i<20;i++)for(const event of ['state','usage','plugin.install'])probe.receive({type:'event',event,data:{i}})`
    const hidden = await idle(burst)
    const resumeAt = host.calls.length
    await send('Target.activateTarget', { targetId })
    if (!nativeHidden) await js('delete document.hidden;document.dispatchEvent(new Event("visibilitychange"))')
    await until('!document.hidden')
    await wait(750)
    const resume = host.calls.slice(resumeAt)
    const end = await js('({errors:probe.errors,url:location.href,long:probe.long})')
    assert.equal(end.url, url)
    assert.deepEqual(network, [])
    assert.deepEqual(failures, [])
    assert.deepEqual(end.errors, [])
    const result = { ...start, nav, clicks, content, add, scroll: { ...scroll, p95: p95(scroll.frames) }, find, plugin, quiet, nativeHidden, hidden, resume, long: end.long }
    console.log(JSON.stringify(result))
    return result
  } finally {
    if (ws?.readyState === 1) { await send('Browser.close').catch(() => {}); ws.close() }
    if (proc.exitCode === null) await Promise.race([exited, wait(3000, null, { ref: false })])
    if (proc.exitCode === null) proc.kill()
    rmSync(root, { recursive: true, force: true, maxRetries: 8, retryDelay: 150 })
  }
}

assert.ok(existsSync(browser), 'Set CHROME_PATH to Edge or Chromium')
const results = []
for (let i = 0; i < runs; ++i) results.push(await run())
const clicks = results.flatMap(r => r.clicks.map(c => c[2]))
console.log({ n: clicks.length, clickP95: p95(clicks), findP95: p95(results.flatMap(r => r.find.times)), pluginP95: p95(results.flatMap(r => r.plugin.times)) })

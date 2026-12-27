// Static contract checks for the built single-file page:
//   - the Kettu 5,000,000 byte limit on plugin/sh.kettu/ui/**;
//   - self-contained shell: one inline script, no links, no iframes, no
//     external resources, no eval/new Function, no XHR/WebSocket/EventSource;
//   - the navigation is exactly three groups / seven pages;
//   - the build source declares the enforced commit, nav and size limit;
//   - the mock golden fixture is complete and free of template leftovers.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { spawnSync } from 'node:child_process'
import { fileURLToPath, pathToFileURL } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const repo = path.resolve(here, '../..')
const uiDir = path.join(repo, 'plugin/sh.kettu/ui')
const htmlPath = path.join(uiDir, 'index.html')
const html = fs.readFileSync(htmlPath, 'utf8')

function walk(dir) {
  const out = []
  for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, ent.name)
    if (ent.isDirectory()) out.push(...walk(p))
    else out.push(p)
  }
  return out
}

test('the default gateway-home sidebar slot opens this console, not a page-only view', () => {
  const dir = path.join(repo, 'plugin')
  const { slots, views } = JSON.parse(fs.readFileSync(path.join(dir, 'plugin.json'), 'utf8')).extensions['sh.kettu']
  const slot = slots.find(s => s.id === 'gateway-home')
  assert.equal(slot.slot, 'sidebar.page')
  assert.equal(slot.view, 'console')
  assert.equal(slot.of, undefined, 'must not be an opt-in alternative')
  const view = views.find(v => v.id === slot.view)
  assert.equal(view.page, undefined)
  assert.equal(view.kind, 'custom')
  assert.equal(path.resolve(dir, view.entry), htmlPath)
})

test('built UI size gate: all files in plugin/sh.kettu/ui total <= 5,000,000 bytes', () => {
  const files = walk(uiDir)
  assert.deepEqual(files.map((f) => path.relative(uiDir, f).replace(/\\/g, '/')), ['index.html'], 'single self-contained index.html')
  const total = files.reduce((n, f) => n + fs.statSync(f).size, 0)
  assert.ok(total <= 5_000_000, `UI is ${total} bytes, over the 5,000,000 byte limit`)
  assert.ok(total > 2_000_000, 'index.html should contain the bundled upstream app, not a stub')
  assert.equal(Buffer.byteLength(html), total)
})

test('single self-contained page: no network resources, iframe, eval, XHR or WebSocket', () => {
  // Exactly one inline script; no script src, no link tags, no iframes.
  assert.equal((html.match(/<script\b/g) || []).length, 1)
  assert.doesNotMatch(html, /<script\b[^>]*\bsrc\s*=/i)
  assert.doesNotMatch(html, /<link\b/i)
  assert.doesNotMatch(html, /<iframe\b/i)
  assert.doesNotMatch(html, /createElement\(\s*["']iframe["']\s*\)/i)
  assert.doesNotMatch(html, /@import\b/i)
  assert.doesNotMatch(html, /url\(\s*["']?https?:/i)
  assert.doesNotMatch(html, /\bsrc\s*=\s*["']https?:/i)

  const open = html.indexOf('<script>')
  const close = html.lastIndexOf('</script>')
  assert.ok(open > 0 && close > open, 'inline script present')
  assert.equal((html.match(/<\/script>/gi) || []).length, 1)
  const js = html.slice(open + '<script>'.length, close)
  const shell = html.slice(0, open)

  // No external stylesheet/font/image URLs in the shell (data: URIs are fine).
  assert.doesNotMatch(shell, /\bhref\s*=\s*["']https?:/i)
  assert.doesNotMatch(shell, /\bsrc\s*=\s*["']https?:/i)
  assert.doesNotMatch(shell, /@import\b/i)

  // The page has no network/scripting escape hatches of its own.
  for (const [label, re] of [
    ['eval', /\beval\s*\(/],
    ['new Function', /\bnew\s+Function\b/],
    ['XMLHttpRequest constructor', /\bnew\s+XMLHttpRequest\b/],
    ['WebSocket constructor', /\bnew\s+WebSocket\b/],
    ['EventSource constructor', /\bnew\s+EventSource\b/],
    ['sendBeacon', /\bsendBeacon\b/],
    ['navigator.serviceWorker', /\bserviceWorker\b/],
    ['modulepreload', /modulepreload/],
    ['permissive Trusted Types default policy', /\.createPolicy\(["']default["']/],
    ['URL mutation', /\blocation\.(?:hash|pathname|search)\s*=(?!=)|\bhistory\.(?:go|back|forward)\s*\(/],
    ['wails runtime import', /\/wails\/runtime\.js/],
    ['location.href = SPONSOR_MAIL', /location\.href\s*=\s*SPONSOR_MAIL/],
  ]) {
    assert.doesNotMatch(js, re, `unexpected ${label} in the bundle`)
  }
  // A string literal "WebSocket" exists only as a translated setting label.
  assert.equal(/\bnew\s+WebSocket\b/.test(js), false)

  // Only the production transport belongs in the view. The test host lives outside the package.
  for (const marker of ['__KG_GOLDEN', '__kgTraceDelay', 'mockCalls', 'mock: unknown', 'syncedMock', '中文模型供应商 1199']) {
    assert.equal(js.includes(marker), false, 'fixture leaked into the view: ' + marker)
  }
  for (const marker of [
    '__kgBridge',
    '__kgApp',
    '__kgRelocate',
    'kgBootError',
    'http.request',
    'http.chunk',
    'uiState.get',
    'uiState.set',
    'kettu.openExternal',
    'openExternal',
    'RATE_MAX_PER_WINDOW',
    '__kgNoop',
    '__kgNavGuard',
  ]) {
    assert.ok(js.includes(marker), 'bundle missing runtime marker: ' + marker)
  }
})

test('sandboxed page has no browser downloads: copy, exports and share images use host/gateway', () => {
  // A Kettu custom page runs in sandbox="allow-scripts": <a download>, Blob
  // downloads, window.open and navigator.clipboard are blocked. The build
  // must route those actions through the plugin host, the native bridge
  // (Tier 3, 0.3.0) or the gateway.
  assert.doesNotMatch(html, /\ba\.download\s*=/, 'no anchor download assignments remain')
  assert.doesNotMatch(html, /pageshare\.js/, 'no browser share module import remains')
  // Go saves each whitelisted export directly; page frames carry no file bytes.
  assert.ok(html.includes('saveExport'))
  assert.doesNotMatch(html, /nativeFileBase64|nativeReadCsv|kg-native-browse/)
  assert.doesNotMatch(html, /location\.href\s*=\s*["']api\/(?:archive|usage)/, 'no direct browser file navigation remains')
  for (const route of ['masking/words/export', 'archive/export', 'usage/requests/export', 'image']) {
    assert.ok(html.includes(route), `gateway export route ${route} is referenced`)
  }
  // Tier 3 (0.3.0): native bridge capabilities are wired; the folder picker
  // button is shown again (the native gateway opens the system picker). The
  // method names are passed as strings to __kgBridge.nativeCall('kettu.'+m).
  for (const marker of ['chooseFolder', 'saveDialog', 'openDialog', 'saveFile', 'readFile', 'nativeLan', 'nativeCapabilities', 'nativeFolder', 'nativeSavePath', 'api/usage/requests.csv', 'api/archive/file']) {
    assert.ok(html.includes(marker), 'native bridge marker missing: ' + marker)
  }
  assert.doesNotMatch(html, /\.pm-browse\{display:\s*none/, 'native folder picker button is no longer hidden')
  assert.match(html, /\.kg-port \.pm-browse\{display:inline-flex/, 'native folder picker button shown for the native picker')
})

test('navigation guard: location calls neutralised, history pure no-op, guard before core scripts', () => {
  const open = html.indexOf('<script>')
  const close = html.lastIndexOf('</script>')
  const js = html.slice(open + '<script>'.length, close)

  // Kettu stops a plugin page on any navigation: no built script may call
  // location.reload()/replace()/assign() (or assign location.href).
  for (const call of ['location.reload(', 'location.replace(', 'location.assign(']) {
    assert.equal(js.includes(call), false, 'bundle still contains ' + call)
  }
  assert.doesNotMatch(js, /location\s*\.\s*(?:reload|replace|assign)\s*\(/, 'bundle calls a location navigation method')
  assert.doesNotMatch(js, /\blocation\.href\s*=(?!=)/, 'bundle assigns location.href')

  // The guard runs first, before the core scripts inside the app factory,
  // and defines window.__kgNoop before any rewritten call uses it.
  const guardAt = js.indexOf('__kgNavGuard')
  const appAt = js.indexOf('window.__kgApp')
  const callAt = js.search(/__kgNoop\s*\(/)
  assert.ok(guardAt >= 0, 'guard script marker missing')
  assert.ok(appAt > guardAt, 'guard script must be emitted before the core scripts')
  assert.ok(callAt > guardAt, 'window.__kgNoop must be defined before rewritten navigation calls')
  assert.ok(js.includes('__kgNoop'), 'bundle missing window.__kgNoop')
  assert.ok(js.includes('a[href]'), 'bundle missing anchor click guard')
  const clickAt = js.indexOf('addEventListener("click"')
  assert.ok(clickAt > guardAt && clickAt < appAt, 'anchor click guard must be installed before the core scripts')

  // The bridge's history wrappers are pure no-ops: the source must not
  // bind or call the real History methods.
  const bridgeSrc = fs.readFileSync(path.join(repo, 'ui/runtime/bridge.js'), 'utf8')
  for (const name of ['replaceState', 'pushState']) {
    const m = new RegExp(`W\\.history\\.${name}\\s*=\\s*function\\s*\\([^)]*\\)\\s*\\{([^}]*)\\}`).exec(bridgeSrc)
    assert.ok(m, `history.${name} wrapper missing from bridge.js`)
    assert.doesNotMatch(m[1], /\b(?:apply|call|bind)\s*\(/, `history.${name} wrapper must not invoke a real history method`)
    assert.doesNotMatch(m[1], /\breplaceState\s*\(|\bpushState\s*\(/, `history.${name} wrapper must not call a real history method`)
  }
  assert.doesNotMatch(bridgeSrc, /realReplace|realPush/, 'old real history method bindings must be gone')

  // The guard source defines the no-op and the capture-phase anchor listener.
  const guardSrc = fs.readFileSync(path.join(repo, 'ui/runtime/guard.js'), 'utf8')
  assert.match(guardSrc, /W\.__kgNoop\s*=\s*noop/)
  assert.match(guardSrc, /addEventListener\(\s*['"]click['"]\s*,\s*onClick\s*,\s*true\s*\)/)
})

test('nav shell: three groups and exactly seven data-view pages in order', () => {
  const open = html.indexOf('<script>')
  const shell = html.slice(0, open)
  const navMatch = /<nav\b[^>]*\bid="nav"[^>]*>([\s\S]*?)<\/nav>/.exec(shell)
  assert.ok(navMatch, '#nav missing from shell')
  const nav = navMatch[1]
  const groups = [...nav.matchAll(/<span\b[^>]*class="nav-gl"[^>]*data-gl="([^"]+)"/g)].map((m) => m[1])
  assert.deepEqual(groups, ['models', 'insights', 'extend'])
  const buttons = [...nav.matchAll(/<button\b[^>]*data-gl="([^"]+)"[^>]*data-view="([^"]+)"/g)].map((m) => [m[1], m[2]])
  assert.deepEqual(buttons, [
    ['models', 'providers'],
    ['models', 'routing'],
    ['models', 'groups'],
    ['models', 'gateway'],
    ['insights', 'usage'],
    ['insights', 'masking'],
    ['extend', 'plugins'],
  ])
  // No removed pages remain in the nav.
  for (const gone of ['agents', 'settings', 'library', 'sessions', 'artifacts', 'gallery', 'skydive']) {
    assert.doesNotMatch(nav, new RegExp(`data-view="${gone}"`), 'removed page still in nav: ' + gone)
  }
})

test('port source declares commit, nav, limit and build option flags', async () => {
  const cfg = await import(pathToFileURL(path.join(repo, 'ui/port.config.mjs')).href)
  assert.equal(cfg.UPSTREAM_COMMIT, '4a359a7a6e7172ebfb11b539c80377bd4b443ba8')
  assert.equal(cfg.UPSTREAM_REPO, 'https://github.com/yetone/magpie')
  assert.equal(cfg.SIZE_LIMIT, 5_000_000)
  assert.deepEqual(cfg.NAV_GROUPS, ['models', 'insights', 'extend'])
  assert.deepEqual(cfg.NAV_VIEWS, ['providers', 'routing', 'groups', 'gateway', 'usage', 'masking', 'plugins'])
  assert.equal(cfg.ASSETS_SUBDIR, 'internal/gui/assets')
  assert.deepEqual(cfg.RUNTIME_FILES, {
    guard: 'ui/runtime/guard.js',
    bridge: 'ui/runtime/bridge.js',
    perf: 'ui/runtime/perf.js',
    relocate: 'ui/runtime/relocate.js',
    boot: 'ui/runtime/boot.js',
    appHelpers: 'ui/runtime/app-helpers.js',
  })
  for (const gone of ['plugins/library/', 'plugins/sessions/', 'plugins/otel/', 'plugins/skydive/', 'plugins/search/']) {
    assert.ok(cfg.EXCLUDE_MODULE_PATTERNS.some((re) => re.test(gone + 'client.js')), 'excluded module pattern missing: ' + gone)
  }
  // The build CLI prints usage on stderr and fails without an upstream checkout.
  const r = spawnSync(process.execPath, [path.join(repo, 'scripts/ui-port.mjs')], { encoding: 'utf8' })
  assert.notEqual(r.status, 0)
  assert.match(r.stderr, /usage: node scripts\/ui-port\.mjs/)
})

test('mock golden fixture is complete and clean', () => {
  const raw = fs.readFileSync(path.join(repo, 'ui/mock/golden.json'), 'utf8')
  assert.ok(!raw.includes('{{'), 'golden.json still contains a template placeholder')
  const g = JSON.parse(raw)
  for (const key of [
    'uiState',
    'settings',
    'state',
    'providers',
    'groups',
    'gateway-trace',
    'usage?period=today',
    'usage-requests',
    'usage-quotas',
    'masking-summary',
    'masking-records',
    'caller-keys',
    'plugins',
    'plugins-listings',
    'plugins-builtin',
  ]) {
    assert.ok(key in g, 'golden.json missing key: ' + key)
  }
  assert.ok(Array.isArray(g.providers.providers) && g.providers.providers.length >= 5)
  assert.ok(Array.isArray(g.groups.groups) && g.groups.groups.length >= 3)
  assert.ok(g.state && typeof g.state === 'object')
  assert.ok(Array.isArray(g['plugins-listings']?.listings ?? g['plugins-listings']) || typeof g['plugins-listings'] === 'object')
  assert.ok(Array.isArray(g['masking-records']?.records ?? g['masking-records']) || typeof g['masking-records'] === 'object')
  assert.ok(g['gateway-trace'].totals && typeof g['gateway-trace'].totals.requests === 'number')
})

test('dead Settings links, statistics receiver and duplicate controls are gone from the bundle', () => {
  // The removed Settings pages (Privacy & Security, Network and sharing)
  // must not survive as visible labels, links or Chinese dead breadcrumbs.
  for (const dead of ['设置 › 隐私与安全', '设置 › 网络与共享', '统计数据接收方', 'Statistics recipient (third party)']) {
    assert.equal(html.includes(dead), false, 'built console still contains dead entry: ' + dead)
  }
  assert.equal(/(?:t|el)\(["']Settings › Privacy & Security["']\)/.test(html), false, 'no Privacy & Security link builder remains')
  assert.equal(/(?:t|el)\(["']Settings › Network and sharing["']\)/.test(html), false, 'no Network and sharing link builder remains')
  assert.equal(/Settings["']\s*\)\s*\+\s*["']\s*›/.test(html), false, 'no dynamic Settings › breadcrumb label remains')

  // The removed duplicate top LAN card, dead #gwOwn settings row and
  // statistics details block are not built.
  assert.equal(html.includes('id="gatewayLan"'), false, 'duplicate top LAN card markup removed')
  assert.equal(html.includes('id="gatewayKeysOff"'), false, 'hidden key-off note removed')

  // Empty embedded lists fold their borders; Context cards and Usage
  // allowance cards share one height in each row.
  assert.ok(html.includes('.kg-embed .list:empty{display:none}'), 'empty merged settings lists collapse')
  assert.ok(html.includes('#contextPane .ctx-agents{align-items:stretch;grid-auto-rows:1fr}'), 'context cards stretch to equal rows')
  assert.ok(html.includes('#contextPane .ctx-tunes{align-items:stretch}'), 'tuned cards stretch to equal rows')
  assert.ok(html.includes('.ctx-tune{height:100%;box-sizing:border-box}'), 'context cards fill their grid area equally')
  assert.ok(html.includes('#view-usage .subscription-usage:not(.tabled){align-items:stretch}'), 'allowance cards stretch to equal rows')
  assert.ok(html.includes('#view-usage .subscription-usage.packed:not(.tabled){grid-auto-rows:auto;row-gap:7px}'), 'allowance rows are content-sized bands')
  assert.ok(html.includes('#view-usage .subscription-usage:not(.tabled)>.subscription-card{height:100%'), 'allowance cards fill their grid row')
  // The packed layout places cards in equal-height rows (grid-row auto per
  // band) instead of pixel spans over a masonry.
  assert.ok(html.includes('/ auto / span 1'), 'packUsage places cards on auto-height row bands')
  assert.equal(/span \$\{Math\.max\(1, h\)\}/.test(html), false, 'packUsage no longer writes pixel row spans')

  // Key management is always shown with the built-in kettu key and reveal panel.
  for (const marker of ['Key management', 'gw-key-default', 'gw-key-reveal', 'gw-key-secret', 'caller-keys/copy-key']) {
    assert.ok(html.includes(marker), 'key management marker missing: ' + marker)
  }
  assert.equal(html.includes('id="rtToSet"'), false, 'dead routing Settings link markup removed')
  assert.equal(html.includes('id="usageToSet"'), false, 'dead usage Settings link markup removed')
})

test('runtime and adaptation sources are present alongside the build script', () => {
  for (const rel of [
    'scripts/ui-port.mjs',
    'ui/port.config.mjs',
    'ui/runtime/guard.js',
    'ui/runtime/bridge.js',
    'ui/runtime/perf.js',
    'ui/runtime/relocate.js',
    'ui/runtime/boot.js',
    'ui/runtime/app-helpers.js',
    'ui/adapt/start.js',
    'ui/adapt/extra-i18n.js',
    'ui/theme/kettu.css',
    'ui/theme/shell.css',
    'ui/mock/golden.json',
  ]) {
    assert.ok(fs.existsSync(path.join(repo, rel)), 'missing ' + rel)
  }
  // Theme files must never self-reference Kettu variables (invalid at
  // computed-value time and transparent in charts).
  const theme = fs.readFileSync(path.join(repo, 'ui/theme/kettu.css'), 'utf8')
  const budget = {
    '--accent': '--primary-from',
    '--green': '--success',
    '--red': '--danger',
    '--amber': '--warning',
  }
  for (const k of Object.keys(budget)) {
    const re = new RegExp(`${k}\\s*:\\s*var\\(${k}\\b`)
    assert.doesNotMatch(theme, re, `kettu.css self-references ${k}`)
  }
})


test('unused native helper chains are absent from the source', () => {
  const source = fs.readFileSync(path.join(repo, 'ui/runtime/app-helpers.js'), 'utf8')
  assert.doesNotMatch(source, /__kg(?:NativeSaveTo|Notify|PickFileDialog|NativeOpenFiles|InstallNativePicker|ObserveInstallForm)\b/)
})

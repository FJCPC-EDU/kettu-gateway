#!/usr/bin/env node
/* Build the Kettu Gateway custom view from an upstream yetone/magpie checkout.
 *
 *   node scripts/ui-port.mjs <upstream-checkout> [--out <dir>] [--no-minify] [--minify esbuild|terser]
 *
 * <upstream-checkout> is a temporary, uncommitted checkout of yetone/magpie
 * at 4a359a7a (it must contain internal/gui/assets). Nothing from the
 * checkout is copied into the repository; the script extracts the seven
 * pages' resources, applies the adaptation in ui/ (transport/storage/theme/
 * navigation/embedded settings), minifies, checks the 5,000,000 byte gate
 * and writes plugin/sh.kettu/ui/index.html.
 */
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { createRequire } from 'node:module'
import {
  UPSTREAM_COMMIT,
  UPSTREAM_REPO,
  ASSETS_SUBDIR,
  SIZE_LIMIT,
  NAV_GROUPS,
  NAV_VIEWS,
  STYLE_FILES,
  CORE_SCRIPTS,
  I18N_FILES,
  EXCLUDE_MODULE_PATTERNS,
  STUB_FUNCTIONS,
  RUNTIME_FILES,
  ADAPT_FILES,
  THEME_FILES,
} from '../ui/port.config.mjs'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')
const pluginRoot = path.join(repoRoot, 'plugin')
const defaultOut = path.join(pluginRoot, 'sh.kettu', 'ui')

const args = process.argv.slice(2)
function flag(name) {
  return args.includes(name)
}
function opt(name, fallback) {
  const i = args.indexOf(name)
  return i >= 0 && args[i + 1] ? args[i + 1] : fallback
}
const positional = args.filter((a, i) => !a.startsWith('--') && !(i > 0 && args[i - 1].startsWith('--') && ['--out', '--minify'].includes(args[i - 1])))
const upstreamArg = positional[0]
if (!upstreamArg) {
  console.error('usage: node scripts/ui-port.mjs <upstream-checkout> [--out <dir>] [--no-minify] [--minify esbuild|terser]')
  process.exit(2)
}
const upstreamRoot = path.resolve(upstreamArg)
const assetsDir = fs.existsSync(path.join(upstreamRoot, ASSETS_SUBDIR))
  ? path.join(upstreamRoot, ASSETS_SUBDIR)
  : upstreamRoot
const outDir = path.resolve(opt('--out', defaultOut))
const minifyMode = flag('--no-minify') ? 'none' : opt('--minify', 'terser')

let esbuild = null
let terser = null
try {
  const req = createRequire(path.join(pluginRoot, 'package.json'))
  esbuild = req('esbuild')
  terser = req('terser')
} catch (e) {
  console.error('Build dependencies (esbuild, terser) are missing. Run: npm --prefix plugin install')
  console.error(String(e && e.message ? e.message : e))
  process.exit(2)
}

if (!fs.existsSync(path.join(assetsDir, 'app.js')) || !fs.existsSync(path.join(assetsDir, 'index.html'))) {
  console.error(`Not an upstream magpie checkout (missing ${ASSETS_SUBDIR}/app.js or index.html): ${upstreamRoot}`)
  process.exit(2)
}

const readText = (rel) => fs.readFileSync(path.join(assetsDir, rel), 'utf8').replace(/\r\n/g, '\n')
const readRepo = (rel) => fs.readFileSync(path.join(repoRoot, rel), 'utf8').replace(/\r\n/g, '\n')

// --------------------------------------------------------------- JS scanners
function findMatching(src, openIdx, openCh = '{', closeCh = '}') {
  let depth = 0
  let mode = null
  for (let i = openIdx; i < src.length; i++) {
    const ch = src[i]
    const next = src[i + 1]
    if (mode === 'line') {
      if (ch === '\n') mode = null
      continue
    }
    if (mode === 'block') {
      if (ch === '*' && next === '/') {
        mode = null
        i++
      }
      continue
    }
    if (mode === 'sq' || mode === 'dq') {
      if (ch === '\\') {
        i++
        continue
      }
      if ((mode === 'sq' && ch === "'") || (mode === 'dq' && ch === '"')) mode = null
      continue
    }
    if (mode === 'tpl') {
      if (ch === '\\') {
        i++
        continue
      }
      if (ch === '`') mode = null
      continue
    }
    if (ch === '/' && next === '/') {
      mode = 'line'
      i++
      continue
    }
    if (ch === '/' && next === '*') {
      mode = 'block'
      i++
      continue
    }
    if (ch === "'") {
      mode = 'sq'
      continue
    }
    if (ch === '"') {
      mode = 'dq'
      continue
    }
    if (ch === '`') {
      mode = 'tpl'
      continue
    }
    if (ch === openCh) depth++
    else if (ch === closeCh) {
      depth--
      if (depth === 0) return i
    }
  }
  return -1
}

function extractZhBlock(objectText) {
  const m = /\n[ \t]+zh:\s*\{/.exec(objectText)
  if (!m) return null
  const open = objectText.indexOf('{', m.index + m[0].indexOf('zh'))
  const close = findMatching(objectText, open)
  if (close < 0) return null
  return objectText.slice(open, close + 1)
}

// Kettu's console has no Settings pages. Rewrite the removed page names in
// bundled prose so neither the dictionaries nor the built artifact carry
// dead breadcrumbs. Only Kettu's own breadcrumbs are touched: "系统设置 ›"
// (macOS System Settings) and other apps' own Settings stay as written.
function pruneDeadSettingsZh(zh) {
  return zh
    .replaceAll('设置 › 隐私与安全', '脱敏设置')
    .replaceAll('设置 › 网络与共享', '网关设置')
    .replaceAll('设置 › 网络 › 添加代理 › SSH', '网关设置中的代理（添加 SSH）')
    .replaceAll('设置 › 模型 › ', '模型设置 › ')
    .replaceAll('设置 › 模型', '模型设置')
    // Hide toasts named Settings › General rows that the console does not
    // have; say only what was hidden.
    .replaceAll('已隐藏这张卡片，在 设置 › 常规 › 智能路由已省 选 开启 即可恢复', '已隐藏这张卡片')
    .replaceAll('已隐藏这个面板，在 设置 › 常规 › 智能路由已省 选 开启 即可恢复', '已隐藏这个面板')
    .replaceAll('已隐藏 Token 行，在 设置 › 常规 › 高级 › 路由组卡片上的 Token 选 开启 即可恢复', '已隐藏 Token 行')
    .replaceAll('已隐藏这一行，在 设置 › 常规 › 高级 › 路由组卡片上的已省 选 开启 即可恢复', '已隐藏这一行')
    .replaceAll('已隐藏快速上手，可在 设置 › 常规 里恢复', '已隐藏快速上手')
    .replaceAll('可在 设置 › 常规 › 退出前询问 里重新打开', '可在退出前询问里重新打开')
    .replace(/^[ \t]*"Privacy & Security": "[^"]*",?\n/gm, '')
    .replace(/^[ \t]*"Network and sharing": "[^"]*",?\n/gm, '')
}

function trimMainI18n(src) {
  const start = src.indexOf('const I18N = {')
  if (start < 0) throw new Error('i18n.js: const I18N not found')
  const open = src.indexOf('{', start)
  const close = findMatching(src, open)
  if (close < 0) throw new Error('i18n.js: I18N object does not close')
  const body = src.slice(open, close + 1)
  const zh = extractZhBlock(body)
  if (!zh) throw new Error('i18n.js: zh block not found')
  return src.slice(0, start) + 'const I18N = {\n  zh: ' + pruneDeadSettingsZh(zh) + '\n};' + src.slice(close + 1)
}

function trimPluginI18n(src) {
  const call = src.indexOf('magpie.strings(')
  if (call < 0) throw new Error('plugin i18n: magpie.strings not found')
  const open = src.indexOf('{', call)
  const close = findMatching(src, open)
  if (close < 0) throw new Error('plugin i18n: strings object does not close')
  const zh = extractZhBlock(src.slice(open, close + 1))
  if (!zh) throw new Error('plugin i18n: zh block not found')
  return src.slice(0, call) + 'magpie.strings({\n  zh: ' + pruneDeadSettingsZh(zh) + '\n});\n'
}

// --------------------------------------------------------- import rewriting
const posix = path.posix
function resolveSpec(fromFile, spec) {
  const dir = posix.dirname(fromFile)
  return posix.normalize(posix.join(dir === '.' ? '' : dir, spec)).replace(/^\.\//, '')
}
function rewriteImports(src, file, collectedDeps) {
  let out = src
  // dynamic import("./x.js") -> __kgImport("resolved")
  out = out.replace(/import\s*\(\s*(["'])(\.{1,2}\/[^"']+?\.js)\1\s*\)/g, (_, _q, spec) => {
    const target = resolveSpec(file, spec)
    if (collectedDeps) collectedDeps.add(target)
    return `__kgImport(${JSON.stringify(target)})`
  })
  // import(new URL("x.js", document.baseURI).href) -> __kgImport("x.js")
  // (document.baseURI is the assets root, so the path is root-relative)
  out = out.replace(/import\s*\(\s*new URL\(\s*(["'])([^"']+?\.js)\1\s*,\s*document\.baseURI\s*\)\.href\s*\)/g, (_, _q, spec) => {
    const target = resolveSpec('index.html', spec)
    if (collectedDeps) collectedDeps.add(target)
    return `__kgImport(${JSON.stringify(target)})`
  })
  // import(variable) with a root-relative "./x.js" string (signAsk sheet)
  out = out.replace(/import\s*\(\s*sheet\s*\)/g, '__kgImport(sheet && String(sheet).replace(/^\\.\\//, ""))')
  // The Wails desktop runtime does not exist in a Kettu custom view.
  out = out.replace(/import\s*\(\s*["']\/wails\/runtime\.js["']\s*\)/g, 'Promise.reject(new Error("wails runtime is not available"))')
  // side-effect static import "./x.js"; -> __kgDep("resolved"); (trailing comment kept)
  out = out.replace(/^[ \t]*import\s+(["'])(\.{1,2}\/[^"']+?\.js)\1\s*;?[ \t]*(\/\/.*)?$/gm, (_, _q, spec, comment) => {
    const target = resolveSpec(file, spec)
    if (collectedDeps) collectedDeps.add(target)
    return `__kgDep(${JSON.stringify(target)});${comment ? ' ' + comment : ''}`
  })
  // A page has no navigation: a mailto/links jump goes through openExternal
  // (window.open is bridged). Upstream assigned location.href in web mode.
  out = out.replace(/location\.href = SPONSOR_MAIL/g, 'window.open(SPONSOR_MAIL, "_blank")')
  // Kettu stops a plugin page the moment it reloads or navigates itself.
  // Neutralise every location.reload()/replace()/assign() call here (core
  // scripts and lazy modules); window.__kgNoop is installed first thing by
  // ui/runtime/guard.js.
  out = out.replace(/\b(?:window\s*\.\s*)?location\s*\.\s*(?:reload|replace|assign)\s*\(/g, 'window.__kgNoop(')
  return out
}

// Module export rewriting: dynamic-imported ES modules become factories
// with an explicit __kgExports object.
function wrapModule(file, src, collectedDeps) {
  const exports = []
  let code = rewriteImports(src, file, collectedDeps)
  code = code.replace(/^[ \t]*export\s+(async\s+)?function\s+([A-Za-z_$][\w$]*)/gm, (_, asyncKw, name) => {
    exports.push(name)
    return `${asyncKw || ''}function ${name}`
  })
  code = code.replace(/^[ \t]*export\s+(const|let|var)\s+([A-Za-z_$][\w$]*)/gm, (_, kw, name) => {
    exports.push(name)
    return `${kw} ${name}`
  })
  code = code.replace(/^[ \t]*export\s+class\s+([A-Za-z_$][\w$]*)/gm, (_, name) => {
    exports.push(name)
    return `class ${name}`
  })
  code = code.replace(/^[ \t]*export\s*\{[^}]*\}\s*;?[ \t]*$/gm, '')
  code = code.replace(/^[ \t]*export\s+default\s+/gm, 'var __kgDefault = ')
  const tail = exports.length
    ? '\n' + exports.map((n) => `__kgExports[${JSON.stringify(n)}] = ${n};`).join('\n')
    : ''
  return { code: code + tail, exports }
}

// -------------------------------------------------------------- app patches
function patchAppJs(src) {
  let out = src
  // Icons go through the Kettu bridge (bridge.icon -> data:/blob:)
  const iconFile = 'img.src = "api/icons/" + encodeURIComponent(name.slice(5));'
  if (!out.includes(iconFile)) throw new Error('app.js icon(file:) patch anchor missing')
  out = out.replace(iconFile, '__kgSetIcon(img, "api/icons/" + encodeURIComponent(name.slice(5)));')

  const iconColor = 'img.src = `icons/${name}.${pngIcons.has(name) ? "png" : "svg"}`;'
  if (!out.includes(iconColor)) throw new Error('app.js icon(color) patch anchor missing')
  out = out.replace(iconColor, '__kgSetIcon(img, name + "." + (pngIcons.has(name) ? "png" : "svg"));')

  const iconMask = 'e.append(maskSpan(`icons/${name}.svg`, () => {'
  if (!out.includes(iconMask)) throw new Error('app.js icon(mask) patch anchor missing')
  out = out.replace(iconMask, 'e.append(__kgMaskSpan(name + ".svg", () => {')

  // Theme: follow Kettu's theme mode when the backend says "system".
  const themeAnchor = 'const want = !theme || theme === "system" ? undefined : theme;'
  if (!out.includes(themeAnchor)) throw new Error('app.js paintTheme patch anchor missing')
  out = out.replace(themeAnchor, 'const want = !theme || theme === "system" ? (window.__kgThemeMode || undefined) : theme;')

  // Never preload lazy modules with <link rel=modulepreload> (no network in a
  // Kettu page; the bundled __kgImport already has them in memory).
  const preloadRe = /  for \(const n of "usefor appearance gatewaymodepref instancename navpages navorder guideback panelkey generalmore loginallow autoresetown acctfind warmnow checkinnow plugincheckins currencyprefs timezone alerts bark agentcompact proxies pluginproxy githubtoken visionpref videogen pipecheck replymodel riskmark egress fallbackall keepheld disabledmodels translatemodel masktry accountdiscovery skillcheckpref passkeys updatesource ramuse clirow autobackup"\.split\(" "\)\)\n    document\.head\.append\(Object\.assign\(document\.createElement\("link"\), \{ rel: "modulepreload", fetchPriority: "low", href: new URL\(map\[`\.\/\$\{n\}\.js`\] \|\| `\.\/\$\{n\}\.js`, location\.href\)\.href \}\)\);/
  if (!preloadRe.test(out)) throw new Error('app.js setPreload patch anchor missing')
  out = out.replace(preloadRe, '  /* Kettu: lazy modules are bundled, no modulepreload links */')

  // Removed pages never become visible: show() maps them to the embedded host.
  const showAnchor = 'async function show(v) {\n  const jump = jumpNext;'
  if (!out.includes(showAnchor)) throw new Error('app.js show patch anchor missing')
  out = out.replace(showAnchor, 'async function show(v) {\n  v = __kgRedirectView(v);\n  const jump = jumpNext;')

  // openSettingsAt: settings live in Gateway (network) and Masking (privacy).
  const osAnchor = '  jumpFrom("settings");\n  if (!await show("settings")) return;\n  if (setQuery) {'
  if (!out.includes(osAnchor)) throw new Error('app.js openSettingsAt patch anchor missing')
  out = out.replace(osAnchor, '  jumpFrom("settings");\n  if (!await show(tab === "privacy" ? "masking" : "gateway")) return;\n  if (setQuery) {')

  // Web-mode external links go through window.open (overridden to openExternal);
  // this one assignment to location.href would navigate away.
  out = out.replace('web ? (location.href = SPONSOR_MAIL) : api("open", { url: SPONSOR_MAIL })', 'api("open", { url: SPONSOR_MAIL })')

  // Kettu performance gate: a hidden page gets zero DOM writes when state
  // reloads. These three cross-page refreshers otherwise touch widgets that
  // live inside #view-usage and #view-groups while another page is shown.
  // Their pages redraw those widgets when opened (usage ledger, groups).
  const archiveAnchor = 'function renderArchive() {\n  const box = $("#ledArchive");\n  if (!box) return;'
  if (!out.includes(archiveAnchor)) throw new Error('app.js renderArchive patch anchor missing')
  out = out.replace(archiveAnchor, 'function renderArchive() {\n  const box = $("#ledArchive");\n  if (!box) return;\n  if (view !== "usage") return; // Kettu: never write into a hidden page')
  const nnAnchor = '  for (const e of document.querySelectorAll("[data-no-names]")) {\n    e.textContent = noNamesSaid();'
  if (!out.includes(nnAnchor)) throw new Error('app.js redrawNoNames patch anchor missing')
  out = out.replace(nnAnchor, '  for (const e of document.querySelectorAll("[data-no-names]")) {\n    const pv = e.closest?.(".view");\n    if (pv && pv.hidden) continue; // Kettu: hidden pages are not rewritten\n    e.textContent = noNamesSaid();')
  const sfxAnchor = '  for (const seg of document.querySelectorAll(".suffix-segs, .suffix-said")) {\n    if (seg.dataset.mode === mode) continue;'
  if (!out.includes(sfxAnchor)) throw new Error('app.js redrawSuffix patch anchor missing')
  out = out.replace(sfxAnchor, '  for (const seg of document.querySelectorAll(".suffix-segs, .suffix-said")) {\n    const pv = seg.closest?.(".view");\n    if (pv && pv.hidden) continue; // Kettu: hidden pages are not rewritten\n    if (seg.dataset.mode === mode) continue;')

  // loadProviders defers the Providers DOM for the Routing pages; defer it
  // for every other page too (providersBehind is rendered on next show).
  const lpAnchor = '  } else if (rtView(view)) { providersBehind = true; markNewPartners(); }\n  else renderProviders();'
  if (!out.includes(lpAnchor)) throw new Error('app.js loadProvidersNow deferral patch anchor missing')
  out = out.replace(lpAnchor, '  } else if (rtView(view)) { providersBehind = true; markNewPartners(); }\n  else if (view !== "providers") { providersBehind = true; }\n  else renderProviders();')

  // renderAgents() runs on every state read even though Kettu removed the
  // Agents page; never draw into the hidden Agents view.
  const raAnchor = 'function renderAgents() {\n  stateWhileFetching();'
  if (!out.includes(raAnchor)) throw new Error('app.js renderAgents patch anchor missing')
  out = out.replace(raAnchor, 'function renderAgents() {\n  if ($("#view-agents").hidden) return; // Kettu: Agents page removed; hidden page gets no DOM writes\n  stateWhileFetching();')

  // Kettu embeds only the Network (Gateway) and Privacy (Masking) settings;
  // links to settings tabs and rows that are not part of the seven-page
  // console are removed rather than left pointing at nothing.
  const whereAnchor = '    where.hidden = gatewayMode; // Settings has no such row then'
  if (!out.includes(whereAnchor)) throw new Error('app.js provider Change in Settings patch anchor missing')
  out = out.replace(whereAnchor, '    where.hidden = true; // Kettu: Settings › General is not part of the console')
  const featAnchor = 'if (tab && (f.on || !$(row)?.closest("[data-feature]"))) to.push('
  if (!out.includes(featAnchor)) throw new Error('app.js featGo settings link patch anchor missing')
  // Kettu: Settings tabs are not pages of this console; built-in rows link
  // to their real page only.
  out = out.replace(featAnchor, 'if (false && tab && (f.on || !$(row)?.closest("[data-feature]"))) to.push(')

  // Dead links to the removed Settings pages now lead to the embedded
  // settings (Masking settings / Gateway settings) on their real pages.
  const discAnchor = '  const go = el("button", "text action", t("Settings › Privacy & Security"));\n  go.onclick = (e) => openSettingsAt(e, "privacy", "#discoveryList .row");'
  if (!out.includes(discAnchor)) throw new Error('app.js discoveryOffLine patch anchor missing')
  out = out.replace(discAnchor, '  const go = el("button", "text action", t("Masking settings"));\n  go.onclick = (e) => openSettingsAt(e, "privacy", "#discoveryList .row");')
  const signInAnchor = '    const go = el("button", "text", t("Settings") + " ›");\n    go.type = "button";\n    go.onclick = (e) => openSettingsAt(e, "privacy", "#signInOpenRow");'
  if (!out.includes(signInAnchor)) throw new Error('app.js sign-in settings link patch anchor missing')
  out = out.replace(signInAnchor, '    const go = el("button", "text", t("Masking settings"));\n    go.type = "button";\n    go.onclick = (e) => openSettingsAt(e, "privacy", "#signInOpenRow");')

  // Never draw the Providers page while another page is shown: remember it
  // is behind and show("providers") renders it on entry. (The function also
  // has a local `const view = $("#view-providers")`, so ask the DOM node
  // itself: the page is active exactly when it is not hidden.)
  const rpAnchor = 'function renderProviders(quiet) {\n  // A refresh can finish under a finger on More, even on another page.'
  if (!out.includes(rpAnchor)) throw new Error('app.js renderProviders patch anchor missing')
  out = out.replace(rpAnchor, 'function renderProviders(quiet) {\n  if ($("#view-providers").hidden) { providersBehind = true; return; }\n  // A refresh can finish under a finger on More, even on another page.')
  const rplAnchor = 'function renderProvidersLoading() {\n  const page = $("#view-providers");'
  if (!out.includes(rplAnchor)) throw new Error('app.js renderProvidersLoading patch anchor missing')
  out = out.replace(rplAnchor, 'function renderProvidersLoading() {\n  const page = $("#view-providers");\n  if (page.hidden) return;')

  // markUpstream() runs after renderQuotas() on Usage as well as after
  // renderProviders(): leave rows on a hidden page alone (their page marks
  // them itself when opened again).
  const markAnchor = '  for (const row of document.querySelectorAll(PV_ROWS + "[data-id]")) {\n    put(row.querySelector(".name"), upstreamOf(row.dataset.id));\n  }\n  for (const card of document.querySelectorAll("#subscriptionUsage > .subscription-card[data-provider]")) {\n    const head = card.querySelector(":scope > .subscription-head");'
  if (!out.includes(markAnchor)) throw new Error('app.js markUpstream patch anchor missing')
  out = out.replace(markAnchor, '  for (const row of document.querySelectorAll(PV_ROWS + "[data-id]")) {\n    const pv = row.closest?.(".view");\n    if (pv && pv.hidden) continue; // Kettu: hidden pages are not rewritten\n    put(row.querySelector(".name"), upstreamOf(row.dataset.id));\n  }\n  for (const card of document.querySelectorAll("#subscriptionUsage > .subscription-card[data-provider]")) {\n    const pv = card.closest?.(".view");\n    if (pv && pv.hidden) continue; // Kettu: hidden pages are not rewritten\n    const head = card.querySelector(":scope > .subscription-head");')

  return out
}

// Display literals in the component closures, outside the translation tables.
// Adapt them here, not by observing / rewriting the live page after every draw.
function patchUI(rel, src, replacements) {
  for (const [anchor, replacement] of replacements) {
    if (!src.includes(anchor)) throw new Error(`${rel}: missing console UI anchor: ${anchor}`)
    src = src.replaceAll(anchor, replacement)
  }
  return src
}

function patchPerformance(rel, src) {
  const change = (from, to) => {
    const i = src.indexOf(from)
    if (i < 0) throw new Error(`${rel}: missing performance anchor: ${from.slice(0, 85)}`)
    src = src.slice(0, i) + to + src.slice(i + from.length)
  }
  if (rel === 'app.js') {
    // The port has no Agents view, and show() already asks for the initial
    // provider snapshot. Do not race cached Agent rows or load it twice.
    change('async function load(again) {', 'async function load(again, refresh) {')
    change('  if (!load.done) renderAgentsLoading();', '  const initial = !load.done;')
    change('    let next = await asked;', '    let next = await asked;\n    if (refresh?.next) return;')
    change('    if (!load.done) {\n      const last = await Promise.race',
      '    if (initial && mode === "panel") {\n      const last = await Promise.race')
    change('    loadCLIs(); // after the rows, never holding them up\n    loadInstalls();',
      '    if (view === "agents") { loadCLIs(); loadInstalls(); }')
    change('if ((view === "providers" || providersPage(view)) && !(editing || adding)) await loadProviders();',
      'if (!initial && (view === "providers" || providersPage(view)) && !(editing || adding)) await loadProviders(refresh);')
    // Only a replaceable back/focus read has a successor. Never suppress a
    // control's own load or the one that first fills an empty list.
    change('flight.done = load(true).finally', 'flight.done = load(true, flight).finally')
    change('function loadProviders() {', 'function loadProviders(refresh) {')
    change('const first = !providers, p = loadProvidersNow();', 'const first = !providers, p = loadProvidersNow(refresh);')
    change('async function loadProvidersNow() {', 'async function loadProvidersNow(refresh) {')
    change('kept = await Promise.race([fresh.then(() => null, () => null), api("providers?last=1").catch(() => null)]);',
      'kept = await __kgLastProviders(fresh);')
    change('  const was = providers;\n  const next = await fresh;', `  const was = providers, wasBusy = editing || adding;
  const next = await fresh;
  if (was && !was.last && refresh?.next) return;
  if (was && !wasBusy && view === "providers" && (editing || adding)) { providersBehind = true; return; }`)
    change('  if (view === "providers") loadUpstream();\n  discoverLocalProviders();',
      '  if (view === "providers") { loadUpstream(); discoverLocalProviders(); }')
    change('function loadBack() {\n  const f = loadBack.flight;\n  if (f && performance.now() - f.at < 1000)',
      `function loadBack(changed) {
  if (document.hidden) return;
  clearTimeout(__kgUsageTimer);
  __kgUsageTimer = 0;
  const f = loadBack.flight;
  if (f && !changed && performance.now() - f.at < 1000)`)
    // Static translations run once after relocation, not on every state event
    // (which would also touch newly mounted controls on other pages).
    change('  setLocale(s.lang);', `  if (!("lang" in applyPrefs) || applyPrefs.lang !== s.lang) {
    applyPrefs.lang = s.lang;
    setLocale(s.lang);
  }`)
    change('  if (fontList === null && !fontListError) loadFonts();',
      '  if (view === "settings" && fontList === null && !fontListError) loadFonts();')
    // Only the leaving and entering views need a visibility mutation. Several
    // plugins observe hidden to start/stop timers or to measure their layouts.
    change('  const toAgents = v === "agents" && v !== view;', '  __kgOpening?.(false);\n  const toAgents = v === "agents" && v !== view;')
    change('for (const id of ["agents", "providers", "plugins", "settings", ...magpie.pages()]) $("#view-" + id).hidden = v !== id;',
      `for (const id of ["agents", "providers", "plugins", "settings", ...magpie.pages()]) {
    const page = $("#view-" + id);
    if (page.hidden !== (v !== id)) page.hidden = v !== id;
  }`)
    change('  magpie.call(v, "open")?.then?.(back);',
      `  const opening = __kgFirstPaint(v);
  if (opening && !await opening) return false;
  magpie.call(v, "open")?.then?.(back);`)
    change('  if (v === "settings") (settingsLoad = loadSettings()).then(back, settingsUnread);',
      `  if (v === "gateway" || v === "masking") {
    if (prefs) __kgEmbed();
    else if (load.done) loadSettings().then(back, settingsUnread);
  }
  if (v === "settings") (settingsLoad = loadSettings()).then(back, settingsUnread);`)

    // Reuse the original provider editor's settings, including plugin check-ins
    // and per-account controls, without populating every hidden Settings tab.
    const from = src.indexOf('  homeProvPrefRows();\n  // A ChatGPT account')
    const to = src.indexOf('  renderTrayUsage(s, keep);', from)
    if (from < 0 || to < 0) throw new Error('app.js: provider preferences block moved')
    const rows = src.slice(from, to)
    change(rows, '  __kgProviderPrefs(s, keep);\n')
    change('function renderSettings() {\n  setPreload(); queueMicrotask(setShow);',
      `function __kgProviderPrefs(s, keep, agent) {
${rows}  if (agent === "claude") renderReplies(s, keep);
}
function renderSettings() {
  if (view !== "settings") {
    if (!prefs) return;
    prefsBase = prefsKeep(prefs);
    __kgDrawn.clear();
    if (provPrefMount) __kgProviderPrefs(prefs, prefsBase, provPrefMount.agent);
    return __kgEmbed();
  }
  setPreload(); queueMicrotask(setShow);`)
    change(`  if (prefs) mountProvPrefs(slots, agent), opened?.();
  else loadSettings().then(() => slots[0].isConnected && (mountProvPrefs(slots, agent), opened?.()), () => {});`,
      `  const mount = () => {
    __kgProviderPrefs(prefs, prefsKeep(prefs), agent);
    mountProvPrefs(slots, agent);
    opened?.();
  };
  if (prefs) mount();
  else loadSettings().then(() => slots[0].isConnected && mount(), () => {});`)
    // Balance data is shared; the Usage page's curves and controls are not.
    change('      loadQuotaHist();', '      if (view === "usage") loadQuotaHist();')
    change('function renderQuotas(lazy) {', 'function renderQuotas(lazy) {\n  if (view !== "usage" && mode !== "panel") return;')
    change('setInterval(() => {\n  for (const s of document.querySelectorAll(".quota-ago[data-ago]"))',
      '__kgWhileShown("#view-usage", () => {\n  for (const s of document.querySelectorAll(".quota-ago[data-ago]"))')
    change('setInterval(async () => {\n  if (document.hidden || !state?.agents',
      '__kgWhileShown("#modal", async () => {\n  if (document.hidden || !state?.agents')
    change('setInterval(renderUpdateBadge, 15 * 60 * 1000);', 'if (!web) setInterval(renderUpdateBadge, 15 * 60 * 1000);')
    change('  renderUpdateBadge();\n  cliBehindOnce();', '  if (!again || !updateLast) renderUpdateBadge();\n  cliBehindOnce();')

    // Preserve the upstream subscription/sign-in, plugin, sponsored, removed
    // and no-results paths. Only the long regular preset grids are windowed.
    change('  adding = true;\n  reEdit(null);\n  readerScrolls(200);', `  const isolated = providers && !adding && !editing && !importing && !importingApps && $("#modal").hidden;
  adding = true;
  if (isolated) {
    // The list stays mounted and is already hidden by .pv-adding.
    draft = null;
    view.classList.add("pv-adding");
    $("#pvHead").hidden = true;
    markNewPartners();
    closeProtoMenu();
    renderAdd(true);
    navSubs();
  } else reEdit(null);
  readerScrolls(200);`)
    change('function renderAdd() {', 'function renderAdd(opening) {\n  renderAdd.close?.(); renderAdd.close = null;')
    change('  drawTiles();\n  if (hadFocus', '  if (opening) catalog.open(drawTiles); else drawTiles();\n  if (hadFocus')
    change('q.oninput = () => { presetQuery = q.value; drawTiles(); };',
      '__kgSearch(q, () => { if (presetQuery !== q.value) { presetQuery = q.value; if (view === "providers") drawTiles(); else providersBehind = true; } });')
    change('  q.onkeydown = (e) => {\n    if (e.key !== "Escape") return;',
      '  q.onkeydown = (e) => {\n    if (e.isComposing || e.keyCode === 229 || e.key !== "Escape") return;')
    change(`  const tiles = el("div", "tiles");
  sheet.append(tiles);
  const drawTiles = () => {
    tiles.replaceChildren();`, `  const root = el("div", "tiles");
  sheet.append(root);
  const catalog = __kgCatalog(root);
  renderAdd.close = catalog.close;
  const drawTiles = () => {
    const tiles = document.createDocumentFragment(), grids = [];`)
    change(`      const rows = providers.presets.filter((p) => p.kind === kind && !globalOf(p))
        .map((p) => [p, chinaOf(p)]).filter(([p, cn]) => hit(p) || (cn && hit(cn)));
      if (!rows.length) continue;
      any = true;
      const grid = section(title, hint);
      for (const [pr, cn] of rows) grid.append(cn ? pairTile(pr, cn) : tile(pr));`,
    `      grids.push(...catalog.section(kind, () => section(title, hint), f));
      if (grids.length) any = true;`)
    change('      tiles.append(none);\n    }\n  };', `      tiles.append(none);
    }
    replaceKeeping(root, [...tiles.childNodes, ...grids]);
    catalog.update();
  };`)
    // Plain preset slots can be rebound while scrolling. tile() is still
    // responsible for every title and for the click's real preset ID.
    change(`function tile(pr) {
  const b = pickRow(pr.icon || "generic", pr.short || pr.name, editing?.preset === pr.id ? " on" : "");`,
      `function tile(pr, slot) {
  const ic = pr.icon || "generic", name = pr.short || pr.name;
  const b = slot || pickRow(ic, name, editing?.preset === pr.id ? " on" : "");
  if (slot) {
    if (slot.firstElementChild.dataset.icon !== ic) slot.firstElementChild.replaceWith(icon(ic));
    slot.dataset.pick = name;
    slot.querySelector(".n").textContent = name;
  }`)
    change('q.oninput = () => { pvQuery = q.value.trim().toLowerCase(); findProviders(); };',
      '__kgSearch(q, () => { const value = q.value.trim().toLowerCase(); if (value !== pvQuery) { pvQuery = value; if (view === "providers") findProviders(); else providersBehind = true; } });')
    change('if (e.key !== "Escape" || !q.value) return;', 'if (e.isComposing || e.keyCode === 229 || e.key !== "Escape" || !q.value) return;')
    change('    row.hidden = !hit;\n    if (hit) n++;', '    if (row.hidden === !!hit) row.hidden = !hit;\n    if (hit) n++;')

    // getAnimations() after each thumb width write forces a layout per
    // switch (especially on Masking). Read/cancel first, then place together.
    change(`  for (const [th, p] of list) {
    for (const a of th.getAnimations()) if (a.id === "thumb") a.cancel();`,
      `  for (const [th] of list) if (thumbPlaced.has(th)) for (const a of th.getAnimations()) if (a.id === "thumb") a.cancel();
  for (const [th, p] of list) {`)
    change('function thumbPut(th, p) { thumbsPut([[th, p]]); }', '')
    change('function thumbRefit(box) {', 'function thumbRefit(box, moves) {')
    change('  thumbPut(th, to);', '  moves.push([th, to]);')
    change(`  for (const { target: box } of es) box.isConnected ? thumbRefit(box) : thumbFit.unobserve(box);
});
addEventListener("resize", () => document.querySelectorAll(".segs").forEach(thumbRefit));`,
      `  const moves = [];
  for (const { target: box } of es) box.isConnected ? thumbRefit(box, moves) : thumbFit.unobserve(box);
  thumbsPut(moves);
});
addEventListener("resize", () => {
  const moves = [];
  for (const box of document.querySelectorAll(".segs")) thumbRefit(box, moves);
  thumbsPut(moves);
});`)

    // Mask *all* changed roots before paint. Walk ancestors rather than doing
    // an N² contains() scan and rebuilding the same matcher for every tile.
    change('function mask(root = view) {\n      const all = finder(), reOf =',
      'function mask(root = view, all = finder()) {\n      const reOf =')
    change('for (const e of roots) if (![...roots].some((o) => o !== e && o.contains(e))) mask(e);',
    `const matcher = roots.size && finder();
      outer: for (const e of roots) {
        for (let p = e.parentElement; p; p = p.parentElement) if (roots.has(p)) continue outer;
        mask(e, matcher);
      }`)
    // The full matcher contains every lean candidate as well. Reject plain
    // labels before running the expensive chain of closest() selectors.
    change('        if (!n.data || SKIP.has(n.parentElement?.tagName) || n.parentElement?.closest',
      '        all.lastIndex = 0;\n        if (!n.data || SKIP.has(n.parentElement?.tagName) || !all.test(n.data) || n.parentElement?.closest')
    change('    sameReads.set(path, { tag, data });', `    sameReads.delete(path);
    sameReads.set(path, { tag, data });
    if (sameReads.size > 4) sameReads.delete(sameReads.keys().next().value);`)
    // The sidebar can also request a mask directly. Keep it on the same
    // bridge, and bound the secondary cache/shelf for monochrome data URLs.
    change('function maskSpan(src, failed) {', `function maskSpan(src, failed) {
  if (src.startsWith("icons/")) return __kgMaskSpan(src.slice(6), failed);`)
    change('      if (!ok) return;\n      if (!maskShelf)', '      if (!ok || document.hidden) return;\n      if (!maskShelf)')
    change('      maskShelf.append(k);', `      maskShelf.append(k);
      if (maskShelf.childElementCount > 128) maskShelf.firstElementChild.remove();`)
    change('    maskLoads.set(src, load);', `    maskLoads.set(src, load);
    if (maskLoads.size > 128) maskLoads.delete(maskLoads.keys().next().value);`)
    change('      oneTone.set(img.src, one);', `      oneTone.set(img.src, one);
      if (oneTone.size > 128) oneTone.delete(oneTone.keys().next().value);`)
    change('modDrawing = Promise.all([modDrawing, p]);', 'modDrawing = Promise.all([modDrawing, p]).then(() => {});')
  }
  if (rel === 'plugins/gateway/client.js') {
    // Search retains matching model rows (and their controls); non-search
    // draws still replace them after a data, permission or selection change.
    change('function renderGatewayModels() {\n  const list = $("#gwModels");\n  list.replaceChildren();',
      `function renderGatewayModels(typed) {
  const list = $("#gwModels");
  const keptRows = typed ? new Map([...list.children].map(row => [row.modelId, row])) : null;
  if (!typed) list.replaceChildren();`)
    change('    q.oninput = () => { modelQuery = q.value; renderGatewayModels(); };',
      '    __kgSearch(q, () => { modelQuery = q.value; if (view === "gateway") renderGatewayModels(true); });')
    change('if (e.key === "Escape" && q.value) { q.value = modelQuery = "";',
      'if (!e.isComposing && e.keyCode !== 229 && e.key === "Escape" && q.value) { q.value = modelQuery = "";')
    change('  const inGroups = canOff(all.filter((m) => !m.group && all.some((g) => g.group && !g.decides && g.members.includes(m.id))));',
      `  const grouped = new Set(all.filter(m => m.group && !m.decides).flatMap(g => g.members));
  const inGroups = canOff(all.filter(m => !m.group && grouped.has(m.id)));`)
    change('  if (!all.length && !media.length) {', '  if (!models.length) list.replaceChildren();\n  if (!all.length && !media.length) {')
    change('  for (const m of models) {\n    const off = !m.group && offs.has(m.id);',
      `  const nextRows = [];
  for (const m of models) {
    const kept = keptRows?.get(m.id);
    if (kept) { keptRows.delete(m.id); nextRows.push(kept); continue; }
    const off = !m.group && offs.has(m.id);`)
    change('    list.append(row);\n  }\n}\n\n// A recent call\'s bodies',
      `    row.modelId = m.id;
    nextRows.push(row);
  }
  replaceKeeping(list, nextRows);
}

// A recent call's bodies`)
  }
  if (rel === 'plugins/gateway/settings.js') {
    // Web-page and remote controls are outside the relocated block.
    change('  renderWebPage(); // Browser access, the section under this one\n  renderRemote(); // Another magpie, under that',
      '  if (view === "settings") { renderWebPage(); renderRemote(); }')
  }
  if (rel === 'plugins/usage/client.js') {
    change('leave() { if (usageTab === "requests") ledLeave(true); },',
      'leave() { clearTimeout(__kgUsageTimer); __kgUsageTimer = 0; if (usageTab === "requests") ledLeave(true); },')
  }
  if (rel === 'plugins/usage/page.js') {
    change('function markBalances() {', 'function markBalances() {\n  if (view !== "providers") return;')
    change('function renderQuotaOff() {', 'function renderQuotaOff() {\n  if (view !== "usage") return;')
  }
  if (rel === 'plugins/redact/page.js') {
    change('setInterval(() => {\n  if (view !== "masking" || document.hidden) return;',
      '__kgWhileShown("#view-masking", () => {\n  if (view !== "masking" || document.hidden) return;')
    for (const fn of ['drawMaskCard', 'drawMaskList', 'drawMaskOne']) {
      change(`function ${fn}() {`, `function ${fn}() {\n  if (view !== "masking" || document.hidden) return;`)
    }
  }
  if (rel === 'plugins/routing/client.js') {
    // Register the page markup at boot (translation, navigation and slot IDs
    // rely on it). Instantiate the large routing stage on first use only. The
    // provider editor, usage details and gallery also have direct entry points.
    change(`      const ready = document.readyState === "loading" ? new Promise((go) => document.addEventListener("DOMContentLoaded", go, { once: true })) : Promise.resolve();
      return ready.then(() => routingPage(this));`,
      `      let started = false;
      const start = () => {
        if (started) return;
        started = true;
        routingPage(this);
      };
      this.open = magpie.page("groups").open = start;
      for (const name of ["routeOf", "routeDeciding", "openRoute", "kindName", "purposeOf", "purposeOptions", "swapWhy", "routedWhy", "routingOpenGroup", "newGroupWith", "routingGroupsFor", "routingAddMember", "routingGalleryOpen"]) {
        window[name] = function lazyRoute(...args) {
          start();
          if (window[name] === lazyRoute) throw new Error("Routing did not register " + name);
          return window[name](...args);
        };
      }
      if (params.has("newgroup") || params.has("shared")) start();`)
    change('  gQ.oninput = (e) => { if (gAway()) window.scrollOnPurpose?.(e, 400); renderGroups(true); gQToList(); };',
      '  __kgSearch(gQ, e => { if (gsec.closest(".view")?.hidden) { gOwed = true; return; } if (gAway()) window.scrollOnPurpose?.(e, 400); renderGroups(true); gQToList(); });')
    change('if (e.key === "Escape" && gQ.value)', 'if (!e.isComposing && e.keyCode !== 229 && e.key === "Escape" && gQ.value)')
    change('  function galHeadMeasure() {\n    const v = galView();\n    if (!v) return;',
      '  function galHeadMeasure() {\n    const v = galView();\n    if (!v || v.hidden || document.hidden) return;')
    change('  setInterval(refreshSessionNames, 15000);', '  __kgWhileShown("#view-routing", refreshSessionNames, 15000);')
    change('      if (heard && !inSight()) {', '      if (!inSight()) {')
    change('        heard = true;', '        if (!inSight()) continue;')
    change('  let heard = false, sightWait = null,', '  let sightWait = null,')
    change('i < 30 && !state.agents.length;', 'i < 30 && !load.done && inSight();')
    change('  else loadGroups();', '  else if (shown() || gShown()) loadGroups();')
    change('    if (gHeld()) { gOwed = true; return false; }',
      '    if (__kgOpening || gHeld() || gsec.closest(".view")?.hidden) { gOwed = true; return false; }')
    change('  part.dirty = groupDirty;', `  part.dirty = groupDirty;
  magpie.page("groups").open = () => { if (gOwed) drawGroupsFree(); };`)
  }
  if (rel === 'sidebars.js') {
    change('    bar.hidden = !ch || sh <= ch + 1;', '    const hidden = !ch || sh <= ch + 1;\n    if (bar.hidden !== hidden) bar.hidden = hidden;')
  }
  if (rel === 'pluginglide.js') {
    change('  const hold = (measure) => {', '  const hold = (measure) => {\n    if (page.hidden || document.hidden) return;')
  }
  if (rel === 'plugingrid.js') {
    change('  const VMORE = 700;', '  const VMORE = 320;')
    // A virtual card scrolled out of the window used to live in made forever.
    // The upstream focus keeper puts the focused card in nodes too.
    change('      replaceKeeping(g, nodes);', `      replaceKeeping(g, nodes);
      for (const [i, node] of v.made) if (node.parentNode !== g) v.made.delete(i);`)
    change('    for (const v of vgrids) v.g.isConnected ? vlayout(v) : vgrids.delete(v);',
      '    for (const v of vgrids) { if (!v.g.isConnected) vgrids.delete(v); else if (!page.hidden && !document.hidden) vlayout(v); }')
  }
  if (rel === 'plugins.js') {
    // The only other reader was Library. Plugin detail already awaits mdLoad.
    change("  mdLoad(); // the Library's skill files read through it too", '')
    change('  q.oninput = () => {\n    query = q.value;', `  q.addEventListener("compositionstart", () => clearTimeout(searchTimer));
  const typing = __kgSearch(q, () => {
    query = q.value;`)
    change('    if (q.value !== query) q.value = query;', '    if (!typing() && q.value !== query) q.value = query;')
    change(`    drawBody();
  };
  q.onkeydown = (ev) => { ev.stopPropagation(); if (ev.key === "Escape" && q.value)`,
    `    drawBody(true);
  });
  q.onkeydown = (ev) => { ev.stopPropagation(); if (!ev.isComposing && ev.keyCode !== 229 && ev.key === "Escape" && q.value)`)
    // A longer query often leaves exactly the same matching cards. Keep them
    // and the plugin grid's virtual scroll state; still issue the final npm read.
    change('      searchShown();\n      drawBody();', `      searchShown();
      if (id === "discover" && shown !== id && !query && firstShelf && listings?.length >= 48) {
        firstShelf = false;
        body.replaceChildren(skeleton(2));
        cancelShelf = __kgAfterPaint(drawBody);
      } else drawBody();`)
    change('  function drawBody() {\n    if (!body) return;', `  let previousSearch, firstShelf = true, cancelShelf;
  function drawBody(typed) {
    cancelShelf?.(); cancelShelf = null;
    if (!body || page.hidden || document.hidden) { shown = null; previousSearch = null; return; }
    const previous = typed === true && previousSearch;
    previousSearch = null;`)
    change('    const all = catalog.filter(match);', `    const all = catalog.filter(match);
    if (f && hits?.loading && !providers?.pluginPartners?.length) {
      previousSearch = all;
      if (previous && all.length === previous.length && all.every((l, i) => l === previous[i])) return;
    }`)
    change('  function draw() {\n    vload();', '  function draw() {\n    if (page.hidden || document.hidden) { shown = null; return; }\n    vload();')
    change('    if (u && npmTries++ < 4) setTimeout(() => askNPM(true), 15000);',
      '    if (u && npmTries++ < 4) setTimeout(() => { if (!page.hidden) askNPM(true); }, 15000);')
  }
  return src
}


// Usage page module patches (lazy module, read by wrapModule).
function patchModule(rel, src) {
  src = patchPerformance(rel, src)
  if (rel === 'instancename.js') {
    src = patchUI(rel, src, [['s.nameEnv || "magpie"', 's.nameEnv || t("Kettu Gateway")']])
  }
  if (rel === 'plugins.js') {
    src = patchUI(rel, src, [
      ['author || l.package)', 'author === "magpie-community" ? t("Community publisher") : author || l.package)'],
      ['const main = el("div", "pm-dbody");', '$&\n    __kgPluginSource(l, by, main);'],
      ['const key = tab + (query ? ":q" : "");', 'const key = locale + ":" + tab + (query ? ":q" : "");'],
    ])
  }
  if (rel === 'plugins/routing/client.js') {
    src = patchUI(rel, src, [
      ['hub.append(logo, el("b", "", "magpie"),', 'hub.append(logo, __kgLabel("Kettu Gateway", "b"),'],
      ['sHead.append(el("span", "label", t("Settings")));', 'sHead.append(__kgLabel("Settings", "span", "label"));'],
      // Settings › Models is not embedded in Kettu; drop the dead link
      // markup entirely so it never flashes before the page initialises.
      ['      <button class="text rt-toset" type="button" id="rtToSet"><span data-t>Settings</span> ›</button>\n', ''],
      ['if (toSet) toSet.onclick = (e) => openSettingsAt(e, "models", "#routeList .row");', 'if (toSet) toSet.hidden = true; // Kettu: Settings › Models is not embedded'],
    ])
  }
  if (rel === 'plugins/usage/client.js') {
    src = patchUI(rel, src, [
      ['      <button class="text us-toset" type="button" id="usageToSet"><span data-t>Settings</span> ›</button>\n', ''],
    ])
  }
  if (rel === 'context.js') {
    src = patchUI(rel, src, [['const json = JSON.stringify([data, (state.clients', 'const json = JSON.stringify([locale, data, (state.clients']])
  }
  if (rel === 'ctxtext.js') {
    // The request-content switch is embedded on Masking; no Settings page.
    src = patchUI(rel, src, [
      ['hidden: "Show request content is off in Settings › Privacy & Security: magpie keeps none of what requests said"', 'hidden: "Show request content is off: Kettu Gateway keeps none of what requests said"'],
      ['const go = el("button", "text", t("Settings › Privacy & Security"));', 'const go = el("button", "text", t("Masking settings"));'],
    ])
  }
  if (rel === 'importapps.js') {
    // The import dialog's source logos are static icons/ assets in upstream;
    // the single-file console has no icons/ folder, so resolve them through
    // the Kettu bridge like every other icon.
    const iconFn = 'const appIcon = (id) => "icons/" + ({ "claude-code": "claudecode-color.svg", codex: "codex-color.svg", opencode: "opencode.svg", agy: "antigravity-color.svg" }[id] || `app-${id}.png`);'
    if (!src.includes(iconFn)) throw new Error('importapps.js appIcon patch anchor missing')
    src = src.replace(iconFn, 'const appIcon = (id) => ({ "claude-code": "claudecode-color.svg", codex: "codex-color.svg", opencode: "opencode.svg", agy: "antigravity-color.svg" }[id] || `app-${id}.png`);')
    for (const [anchor, replacement] of [
      ['tlogo.src = appIcon(s.id);', '__kgSetIcon(tlogo, appIcon(s.id));'],
      ['logo.src = appIcon(s.id);', '__kgSetIcon(logo, appIcon(s.id));'],
    ]) {
      if (!src.includes(anchor)) throw new Error(`importapps.js logo patch anchor missing: ${anchor}`)
      src = src.replace(anchor, replacement)
    }
  }
  if (rel === 'plugins/redact/settings.js') {
    // Kettu pages are sandboxed (no browser download). Tier 3 (0.3.0): ask
    // the system's "Save as" dialog (native bridge) and write the list to the
    // folder the user picked; cancelling the dialog writes nothing. Hosts
    // without the native dialog fall back to the gateway's Downloads export.
    const a = `  if (web) {
    const a = el("a");
    a.href = URL.createObjectURL(new Blob([text + "\\n"], { type: "text/plain;charset=utf-8" }));
    a.download = name + ".txt";
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 60e3);
    return;
  }`
    if (!src.includes(a)) throw new Error('redact/settings.js saveWords patch anchor missing')
    src = src.replace(a, `  // Kettu (0.3.0): native Save as dialog first; gateway Downloads export as fallback.
  {
    const r = await __kgNativeSaveAs(name + ".txt", t("Export"), { text: text + "\\n" });
    if (r.ok) { status(t("Saved to {path}", { path: r.path }), "ok"); return; }
    if (r.canceled) return;
    // native dialogs unavailable: fall through to the gateway's Downloads export
  }`)
    // Tier 3 (0.3.0): "Choose a file…" opens the native open dialog when the
    // bridge has one (files.read through bridge.openDialog + bridge.readFile);
    // otherwise the upstream hidden <input type=file> click stays as before.
    // The chosen text is added to the import box exactly like a file picked
    // through the input (one word a line, appended to what is typed).
    const pickClick = `  pick.onclick = () => file.click();`
    if (!src.includes(pickClick)) throw new Error('redact/settings.js word-import-file patch anchor missing')
    src = src.replace(pickClick, `  pick.onclick = async () => {
    // Kettu (0.3.0): the native open dialog reads the file through the bridge.
    const r = await __kgNativeOpenText(WORDS_FILE_MAX);
    if (r === null) return file.click(); // native dialog unavailable: upstream input
    if (!r) return; // cancelled
    if (r.tooBig) return void status(t("{name} is too big for a list of words", { name: r.name }), "err");
    const had = area.value.replace(/\\s+$/, "");
    area.value = had ? had + "\\n" + r.text : r.text;
    wordImport = { key, text: area.value };
    counted();
    area.focus(NO_SCROLL);
  };`)
  }
  if (rel === 'plugins/usage/page.js') {
    // Settings › Allowances is not embedded in Kettu; drop its dead link.
    const toSet = '  if (toSet) toSet.onclick = (e) => openSettingsAt(e, "usage", "#quotaLeftRow");'
    if (!src.includes(toSet)) throw new Error('usage/page.js #usageToSet patch anchor missing')
    src = src.replace(toSet, '  if (toSet) toSet.hidden = true; // Kettu: Settings › Allowances is not embedded')
    // Kettu: the allowance cards line up in equal-height rows instead of
    // being packed into a masonry of uneven columns: each row is as tall as
    // its tallest card, so the cards in a row share one top and bottom (a
    // tall card only stretches its own row), and the grid keeps as many
    // equal columns as fit the width. The placement is done with grid
    // rows (grid-row per band), not pixel spans: a span is costed from
    // the row heights, which a stretch rule would make circular.
    const place = '  const place = (n, hs) => {\n    const { at, ends } = usagePlace(n, hs);\n    const tall = Math.max(...ends) - USAGE_GAP;\n    // what stands empty under the columns\' ends, by the columns\' width\n    const empty = ends.reduce((s, e) => s + tall - (e - USAGE_GAP), 0) * (width - (n - 1) * USAGE_GAP) / n;\n    return { n, at, tall, empty };\n  };'
    if (!src.includes(place)) throw new Error('usage/page.js packUsage place anchor missing')
    src = src.replace(place, `  const place = (n, hs) => {
    // Kettu: equal-height rows; each row as tall as its tallest card
    const at = [];
    for (let r = 0; r * n < hs.length; r++) hs.slice(r * n, r * n + n).forEach((_, c) => at.push([c, r, 0]));
    const tall = Math.ceil(hs.length / n) * (Math.max(0, ...hs) + USAGE_GAP);
    return { n, at, tall, empty: 0 };
  };`)
    const loop = '    for (let n = most; n >= Math.max(1, most - 1); n--) {\n      if (waits && kept && n !== kept && kept >= most - 1 && kept <= most) continue;\n      columns(n);\n      const p = place(n, heights());\n      if (!best) best = p;\n      else if (p.tall <= best.tall * 1.3 && p.empty < best.empty * 0.6) best = p;\n    }'
    if (!src.includes(loop)) throw new Error('usage/page.js packUsage column loop anchor missing')
    src = src.replace(loop, '    columns(most);\n    best = place(most, heights());')
    const folded = 'function foldedHeights(cards, hs) {\n  const row = Math.max(0, ...hs.filter((h, i) => cards[i].dataset.folded == 1)) + USAGE_GAP;\n  const all = cards.every((c) => c.dataset.folded);\n  return hs.map((h, i) => row > USAGE_GAP && (cards[i].dataset.folded == 1 || all && cards[i].dataset.folded) ? Math.ceil((h + USAGE_GAP) / row - .01) * row - USAGE_GAP : h);\n}'
    if (!src.includes(folded)) throw new Error('usage/page.js foldedHeights anchor missing')
    src = src.replace(folded, 'function foldedHeights(cards, hs) {\n  return hs; // Kettu: grid rows already stretch every card in a row equally\n}')
    const areas = '  best.at.forEach(([c, top, h], i) => {\n    const area = `${top + 1} / ${c + 1} / span ${Math.max(1, h)} / span 1`;\n    if (cards[i].style.gridArea !== area) cards[i].style.gridArea = area;\n    const min = cards[i].dataset.folded == 1 || allFolded && cards[i].dataset.folded || held[i] ? h + "px" : "";\n    if (cards[i].style.minHeight !== min) cards[i].style.minHeight = min;\n  });'
    if (!src.includes(areas)) throw new Error('usage/page.js packUsage areas anchor missing')
    src = src.replace(areas, `  best.at.forEach(([c, row], i) => {
    const area = \`\${row + 1} / \${c + 1} / auto / span 1\`;
    if (cards[i].style.gridArea !== area) cards[i].style.gridArea = area;
    if (cards[i].style.minHeight) cards[i].style.minHeight = "";
  });`)
    const usagePlace = 'function usagePlace(n, hs) {\n  const ends = Array(n).fill(0), at = [];\n  for (const h of hs.map(Math.ceil)) {\n    // the leftmost of those ending within a pixel of the highest\n    const low = Math.min(...ends), c = ends.findIndex((e) => e <= low + 1);\n    at.push([c, ends[c], h]);\n    ends[c] += h + USAGE_GAP;\n  }\n  return { at, ends };\n}'
    if (!src.includes(usagePlace)) throw new Error('usage/page.js usagePlace anchor missing')
    src = src.replace(usagePlace, `function usagePlace(n, hs) {
  // Kettu: equal-height rows; [column, band row, card height]
  const at = [], rowH = [];
  for (let r = 0; r * n < hs.length; r++) {
    const band = hs.slice(r * n, r * n + n).map(Math.ceil), h = Math.max(...band);
    rowH.push(h);
    band.forEach((_, c) => at.push([c, r, h]));
  }
  return { at, rowH, ends: Array(n).fill(0) };
}`)
    const layout = '  const hs = rects.map((r) => r.height), now = usagePlace(n, hs).at;\n  const left = [];\n  now.forEach(([c], i) => { left[c] ??= rects[i].left; });\n  if (left.length < n || left.includes(undefined)) return null;\n  const top0 = rects[0].top - now[0][1];\n  return (order) => {\n    const at = [];\n    usagePlace(n, order.map((i) => hs[i])).at.forEach(([c, top], k) => { at[order[k]] = { left: left[c], top: top0 + top }; });\n    return at;\n  };'
    if (!src.includes(layout)) throw new Error('usage/page.js usageLayout anchor missing')
    src = src.replace(layout, `  const hs = rects.map((r) => r.height), now = usagePlace(n, hs);
  const left = [];
  now.at.forEach(([c], i) => { left[c] ??= rects[i].left; });
  if (left.length < n || left.includes(undefined)) return null;
  const rowTop = []; for (let r = 0, top = rects[0].top; r < now.rowH.length; r++) { rowTop[r] = top; top += now.rowH[r] + USAGE_GAP; }
  return (order) => {
    const at = [];
    usagePlace(n, order.map((i) => hs[i])).at.forEach(([c, r], k) => { at[order[k]] = { left: left[c], top: rowTop[r] }; });
    return at;
  };`)
    // Own-request detail links point at Settings › Models rows, which are
    // not part of the console; keep the request kind name, drop the link.
    const own = '  return a ? { name, where: [t("Settings"), t("Models"), ...a.slice(2).map((w) => t(w))], go: (e) => openSettingsAt(e, a[0], a[1]) } : { name, where: [] };'
    if (!src.includes(own)) throw new Error('usage/page.js ownAsk patch anchor missing')
    src = src.replace(own, '  return a ? { name, where: [] } : { name, where: [] }; // Kettu: Settings › Models is not embedded')
    // Kettu pages are sandboxed (no browser download). Tier 3 (0.3.0):
    // downloadArchive / #ledExport ask the native "Save as" dialog and write
    // the file to the path the user picked (cancel writes nothing); hosts
    // without the native dialog fall back to the gateway's Downloads export.
    const dl = `  if (web) {
    const a = el("a");
    a.href = "api/archive/file?" + q;
    a.download = "";
    a.click();
    return;
  }`
    if (!src.includes(dl)) throw new Error('usage/page.js downloadArchive patch anchor missing')
    src = src.replace(dl, `  // Kettu (0.3.0): the native Save as dialog writes the archive file to the folder the user picked.
  {
    const path = await __kgNativeSavePath("magpie-request-" + String(aid || "call").replace(/[^\\w.-]+/g, "-") + ".json", t("Download"), "");
    if (path !== null) {
      const data = await __kgNativeReadArchive(q);
      if (data && data.base64) {
        const r = await __kgNativeSaveFile(path, data, true);
        status(t("Saved to {path}", { path: r.path || path }), "ok");
      } else if (typeof status === "function") status(t("Couldn't read the archive"), "err");
      return;
    }
    // native dialog unavailable: fall through to the gateway's Downloads export
  }`)
    const csv = `    if (web) {
      const a = el("a");
      a.href = "api/usage/requests.csv?" + ledParams();
      a.download = "";
      a.click();
      return;
    }`
    if (!src.includes(csv)) throw new Error('usage/page.js ledExport patch anchor missing')
    src = src.replace(csv, `    // Kettu (0.3.0): native Save as dialog first; the gateway's CSV text (GET /api/usage/requests.csv) is written to the chosen path.
    try {
      const path = await __kgNativeSavePath("kettu-gateway-requests.csv", t("Export CSV"), "");
      if (path !== null) {
        if (!path) return;
        const csvOut = await __kgNativeReadCsv(String(ledParams()));
        if (csvOut === null) return;
        const r = await __kgNativeSaveFile(path, { text: csvOut });
        status(t("Saved to {path}", { path: r.path || path }), "ok");
        return;
      }
      // native dialog unavailable: fall through to the gateway's Downloads export
    } catch (e) { /* native save failed: fall through to the gateway's Downloads export */ }`)
  }
  if (rel === 'plugins/routing/sharecard.js') {
    // Kettu pages are sandboxed: share images go through the gateway's
    // /api/image (save to Downloads, or copy the PNG to the clipboard).
    const hand = `    if (web) {
      await import("../../pageshare.js");
      return pageShare("", save, { png, name });
    }`
    if (!src.includes(hand)) throw new Error('routing/sharecard.js hand patch anchor missing')
    src = src.replace(hand, '    // Kettu: the gateway copies or saves the PNG.')
    const auto = '    if (!web || (navigator.clipboard?.write && window.ClipboardItem)) doCopy();'
    if (!src.includes(auto)) throw new Error('routing/sharecard.js auto-copy patch anchor missing')
    src = src.replace(auto, '    doCopy(); // Kettu: the gateway copies the PNG; the page clipboard is sandboxed')
  }
  if (rel === 'plugins/usage/page.js') {
    // renderUsageEvery() rewrites #usageReload.title (and the Refresh-every
    // button) every time a read finishes. A read can finish after the reader
    // left the page: keep hidden pages untouched; open() redraws it.
    const a = 'function renderUsageEvery() {\n  const cur = USAGE_EVERY.find(([n]) => n === usageEvery);'
    if (!src.includes(a)) throw new Error('plugins/usage/page.js renderUsageEvery patch anchor missing')
    src = src.replace(a, 'function renderUsageEvery() {\n  if ($("#view-usage").hidden) return; // Kettu: hidden page, drawn on open\n  const cur = USAGE_EVERY.find(([n]) => n === usageEvery);')
  }
  return src
}

// ------------------------------------------------------------- nav & markup
function buildNavHtml(html) {
  const navRe = /<nav class="seg" id="nav"[^>]*>([\s\S]*?)<\/nav>/
  const m = navRe.exec(html)
  if (!m) throw new Error('index.html: #nav not found')
  const inner = m[1]
  const tokenRe = /<(button|span)\b[^>]*>[\s\S]*?<\/\1>/g
  let tok
  const kept = []
  while ((tok = tokenRe.exec(inner))) {
    const raw = tok[0]
    const tag = tok[1]
    if (tag === 'button') {
      const vm = /data-view="([^"]+)"/.exec(raw)
      if (!vm || !NAV_VIEWS.includes(vm[1])) continue
      let btn = raw
      if (vm[1] === 'providers' && !/class="/.test(btn)) {
        btn = btn.replace(/^<button\b/, '<button class="on" aria-current="page"')
      } else if (vm[1] === 'providers') {
        btn = btn.replace(/class=""/, 'class="on" aria-current="page"')
      }
      kept.push('    ' + btn)
    } else {
      const gm = /data-gl="([^"]+)"/.exec(raw)
      if (!gm || !NAV_GROUPS.includes(gm[1])) continue
      kept.push('    ' + raw)
    }
  }
  if (!kept.length) throw new Error('index.html: no nav entries kept')
  return kept.join('\n')
}

function buildShellHtml(upstreamHtml) {
  const bodyStart = upstreamHtml.indexOf('<body')
  const bodyOpenEnd = upstreamHtml.indexOf('>', bodyStart)
  const bodyClose = upstreamHtml.lastIndexOf('</body>')
  if (bodyStart < 0 || bodyClose < 0) throw new Error('index.html: body not found')
  let body = upstreamHtml.slice(bodyOpenEnd + 1, bodyClose)
  // drop upstream script tags (bundled separately)
  body = body.replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, '')
  // drop comments to keep the single-file size down
  body = body.replace(/<!--[\s\S]*?-->/g, '')
  // replace the nav contents with the Kettu three-group / seven-page nav
  const navHtml = buildNavHtml(upstreamHtml)
  body = body.replace(/(<nav class="seg" id="nav"[^>]*>)[\s\S]*?(<\/nav>)/, (_, open, close) => `${open}\n${navHtml}\n  ${close}`)
  // Drop the old wordmark and its embedded mascot paths before first paint.
  const brand = /<div class="brand">[\s\S]*?<\/div>/
  if (!brand.test(body)) throw new Error('index.html: brand element missing')
  body = body.replace(brand, '<div class="brand"><span data-t>Kettu Gateway</span></div>')
  return body.trim()
}

// Strip url() references to assets that are not part of the single file.
function patchCss(css) {
  return css
    .replace(/url\((["']?)xq_(dark|light)\.jpg\1\)/g, 'none')
    .replace(/@import\s+url\([^)]*\)\s*;?/g, '')
}

// Core scripts are classic scripts sharing one global scope upstream. In the
// port they share one function scope, so an early script's top-level code that
// read app.js's `let prefs` (upstream it resolved the #prefs element named
// property, as app.js had not run yet) would hit the temporal dead zone.
// Point that one read at window.prefs, where the named property lives.
function patchCore(rel, src) {
  if (rel === 'plugins/gateway/client.js') {
    const a = 'let hidRead = prefs ? !!prefs.requestTextHidden : null;'
    if (!src.includes(a)) throw new Error('gateway/client.js prefs patch anchor missing')
    src = src.replace(a, 'let hidRead = window.prefs ? !!window.prefs.requestTextHidden : null;')
    // Only the arbitrary loopback example changes. Use the same example in
    // the folded summary, copy buttons, guide and snippets. Never substitute
    // a selected gateway key or decide whether to show it by its value.
    src = patchUI(rel, src, [
      ['remote ? "" : "magpie";', 'remote ? "" : "kettu";'],
      ['if (secret === "magpie") note.append', 'if (!remote && !key) note.append'],
      ['(b, m, k = "magpie")', '(b, m, k = "kettu")'],
      ['copyBtn("magpie", t("Key"))', 'copyBtn("kettu", t("Key"))'],
      ['k.append(el("code", "", "magpie"))', 'k.append(el("code", "", "kettu"))'],
      ['"guide-gw-v guide-gw-key", "magpie"', '"guide-gw-v guide-gw-key", "kettu"'],
      // Key management is a first-class section on Gateway, using the
      // gateway's caller-keys API; the default kettu key is listed and the
      // plaintext rules match the API (shown once on creation, or on Show).
      ['<span class="label" data-t>Gateway keys</span><span class="grow"></span><button class="text" id="gatewayKeysUsage" hidden data-t>Hide usage</button><button class="text" id="accountGroups" data-t>Account groups</button><button class="text" id="addGatewayKey" data-t>Add gateway key</button>', '<span class="label" data-t>Key management</span><span class="grow"></span><button class="text" id="gatewayKeysUsage" hidden data-t>Hide usage</button><button class="text" id="accountGroups" hidden data-t>Account groups</button><button class="text" id="addGatewayKey" data-t>New key</button>'],
      ['<section id="gatewayKeysBlock" hidden>', '<section id="gatewayKeysBlock">'],
      ['<p class="usage-note" data-t>Create a gateway key for each client. Usage is counted separately for each key.</p>', '<p class="usage-note" data-t>Default key kettu works on this computer only. Create a key for each client or device; the full key is shown once, when created.</p>'],
      ['<p class="usage-note gw-keys-off" id="gatewayKeysOff" hidden data-t>Gateway keys are for other computers, a tunnel to this one such as Cloudflare Tunnel, and web pages: they are added here once Share on local network is on, or a web page is listed in Settings. Agents on this computer need none.</p>\n', ''],
      ['  <div id="gatewayLan"></div>\n', ''],
      ['function gwKeysShown() {\n  return !!(providers?.gateway.lan || prefs?.corsOrigins?.length);\n}', 'function gwKeysShown() {\n  return true; // Kettu: key management is always available\n}'],
      ['  $("#gatewayKeysOff").hidden = shown;\n', ''],
      // LAN sharing is configured once, in the embedded Gateway settings.
      ['function renderGatewayLan() {\n  const g = providers.gateway;\n  const box = $("#gatewayLan");\n  box.replaceChildren();', 'function renderGatewayLan() {\n  const box = $("#gatewayLan");\n  if (box) { box.hidden = true; box.replaceChildren(); }\n  return; // Kettu: LAN sharing is configured once, in the embedded Gateway settings\n  const g = providers.gateway;\n  box.replaceChildren();'],
      // Port, allowed addresses and model IDs have real controls in the
      // embedded settings below; drop the dead Settings › Network row.
      ['  const r = el("div", "row pref"), who = el("div", "who"), go = el("button", "text", t("Settings") + " › " + $("#setTab-network").textContent);\n  who.append(el("div", "name", t("Port, allowed addresses and model ids")));\n  go.type = "button";\n  go.onclick = (e) => openSettingsAt(e, "network", "#portList .row");\n  r.append(who, go);\n  box.replaceChildren(...rows, r);', '  box.replaceChildren(...rows); // Kettu: port, allowed addresses and model IDs live in the embedded Gateway settings\n  const ownHead = $("#gwOwnHead");\n  if (ownHead) ownHead.hidden = !f || !box.childElementCount;'],
      // Show request content off: point at the embedded Masking settings.
      ['  const p = el("div", "none call-hidden", t("Show request content is off in Settings › Privacy & Security: magpie keeps none of what requests said"));\n  const go = el("button", "text", t("Settings › Privacy & Security"));', '  const p = el("div", "none call-hidden", t("Show request content is off: Kettu Gateway keeps none of what requests said"));\n  const go = el("button", "text", t("Masking settings"));'],
    ])
  }
  if (rel === 'plugins/gateway/keys.js') {
    const top = 'let gatewayKeys = null, gatewayKeyDraft = null, gatewayKeysBusy = false;'
    if (!src.includes(top)) throw new Error('gateway/keys.js state patch anchor missing')
    src = src.replace(top, top + '\nlet gatewayKeyReveal = null; // Kettu: full key shown once on creation, or after an explicit Show click')
    // Remember the plaintext returned by add-key/rotate-key (the API only
    // ever returns it once) so the UI can show it until the user dismisses it.
    const act = '    gatewayKeys = out.keys || [];\n    gatewayAccountNames = out.accountNames || gatewayAccountNames;\n    gatewayAccountGroups = out.accountGroups || gatewayAccountGroups;\n    // a key being named stays through what is done to another\n    if (action === "add-key") gatewayKeyDraft = null;'
    if (!src.includes(act)) throw new Error('gateway/keys.js gatewayKeyAction patch anchor missing')
    src = src.replace(act, `    gatewayKeys = out.keys || [];
    gatewayAccountNames = out.accountNames || gatewayAccountNames;
    gatewayAccountGroups = out.accountGroups || gatewayAccountGroups;
    if ((action === "add-key" || action === "rotate-key") && out.secret) {
      const made = action === "add-key" ? gatewayKeys[gatewayKeys.length - 1] : gatewayKeys.find((x) => x.id === body?.key);
      if (made) gatewayKeyReveal = { id: made.id, secret: out.secret, created: action === "add-key" };
    }
    if (gatewayKeyReveal && !gatewayKeys.some((x) => x.id === gatewayKeyReveal.id)) gatewayKeyReveal = null;
    // a key being named stays through what is done to another
    if (action === "add-key") gatewayKeyDraft = null;`)
    // Kettu always generates a random key; hide the optional own-key field.
    const own = '  own.autocomplete = "off";'
    if (!src.includes(own)) throw new Error('gateway/keys.js own-key patch anchor missing')
    src = src.replace(own, '  own.autocomplete = "off";\n  own.hidden = true; // Kettu: the gateway generates the random key')
    // Default kettu row + one-time reveal + explicit show controls.
    const helpers = `// Kettu: the built-in loopback default key shown alongside created keys,
// and the plaintext reveal used on creation or an explicit Show click.
function gatewayDefaultKeyRow() {
  const row = el("div", "acc gw-key-default in-use");
  const tick = el("span", "dot tick");
  tick.append(svg(CHECK, 10, 2.2));
  row.append(tick, el("span", "n", t("Default key")), el("span", "plan mono", "kettu"), copyBtn("kettu", t("Gateway key")), el("span", "grow"), el("span", "gw-key-tag", t("Loopback")));
  return row;
}
function gatewayKeyShowBtn(k) {
  const showing = gatewayKeyReveal?.id === k.id && !gatewayKeyReveal.created;
  const b = el("button", "text gw-key-show", t(showing ? "Hide key" : "Show key"));
  b.type = "button";
  b.onclick = async () => {
    if (showing) { gatewayKeyReveal = null; renderGatewayKeys(); return; }
    try {
      const out = await api("caller-keys/copy-key", { key: k.id });
      if (out?.secret) { gatewayKeyReveal = { id: k.id, secret: out.secret, created: false }; renderGatewayKeys(); }
    } catch (e) { status(t(e.message), "err"); }
  };
  return b;
}
function gatewayKeyRevealPanel() {
  const r = gatewayKeyReveal;
  if (!r || !r.secret) return null;
  const k = gatewayKeys?.find((x) => x.id === r.id);
  if (!k) return null;
  const box = el("div", "gw-key-reveal");
  const head = el("div", "gw-key-reveal-head");
  head.append(el("b", "", t(r.created ? "Key created" : "Key value")), el("span", "grow"));
  const hide = el("button", "text", t("Hide"));
  hide.type = "button";
  hide.onclick = () => { gatewayKeyReveal = null; renderGatewayKeys(); };
  head.append(hide);
  const line = el("div", "gw-key-reveal-line");
  line.append(el("code", "gw-key-secret", r.secret));
  const cp = el("button", "text primary", t("Copy key"));
  cp.type = "button";
  cp.onclick = () => copy(r.secret, t("Gateway key"), cp);
  line.append(cp);
  box.append(head, line, el("div", "gw-key-reveal-note", t(r.created ? "This is the only time the full key is shown. Store it somewhere safe." : "Shown until you hide it. It is never stored on this page.")));
  return box;
}

`
    const fn = 'function renderGatewayKeys() {'
    if (!src.includes(fn)) throw new Error('gateway/keys.js renderGatewayKeys patch anchor missing')
    src = src.replace(fn, helpers + fn)
    src = patchUI(rel, src, [
      ['  const list = el("div", "accts gw-keys");', '  const list = el("div", "accts gw-keys");\n  list.append(gatewayDefaultKeyRow()); // Kettu: built-in kettu loopback key'],
      ['copyCallerKeyBtn(k), el("span", "grow"), ...gatewayGroupBadge(k)', 'copyCallerKeyBtn(k), gatewayKeyShowBtn(k), el("span", "grow"), ...gatewayGroupBadge(k)'],
      ['  $("#gatewayKeysOff").hidden = gwKeysShown();\n', ''],
      ['  box.append(list);\n  gatewayKeysArrange(list, rows);', '  const reveal = gatewayKeyRevealPanel();\n  if (reveal) box.append(reveal);\n  box.append(list);\n  gatewayKeysArrange(list, rows);'],
    ])
  }
  if (rel === 'plugins/redact/page.js') {
    // Kettu: masking settings are embedded on the Masking page. Remove every
    // "Settings › Privacy & Security" link (including after toggling masking
    // off and on again), and point the remaining rule/request-content jumps
    // at the embedded rows with plain labels.
    src = patchUI(rel, src, [
      ['    // back to its settings (netube99 on X), at its one switch\n    const set = el("button", "link", t("Settings") + " › " + $("#setTab-privacy").textContent);\n    set.type = "button";\n    set.onclick = (e) => openSettingsAt(e, "privacy", "#maskMasterRow");\n    acts.append(set, maskOffButton());', '    acts.append(maskOffButton()); // Kettu: masking settings are embedded on this page'],
      ['  const also = el("span", "msk-also");\n  const link = el("button", "text", t("Settings › Privacy & Security"));\n  link.type = "button";\n  link.onclick = (e) => openSettingsAt(e, "privacy", "#maskMasterRow");\n  also.append(el("span", "", t("You can also change it in")), link);\n  box.append(s, el("h2", "", t("Requests go to vendors as they are")),', '  box.append(s, el("h2", "", t("Requests go to vendors as they are")),'],
      ['    b, also);', '    b);'],
      ['  const link = el("button", "text", t("Settings › Privacy & Security"));\n  link.type = "button";\n  link.onclick = (e) => openSettingsAt(e, "privacy", "#maskMasterRow");\n  box.append(" ", link);\n', ''],
      ['  const rules = el("button", "text", t("See the rules in Settings"));', '  const rules = el("button", "text", t("Masking rules"));'],
      ['t("Show request content is off in Settings › Privacy & Security: magpie keeps none of what requests said")', 't("Show request content is off: Kettu Gateway keeps none of what requests said")'],
      ['const go = el("button", "text", t("Settings › Privacy & Security"));', 'const go = el("button", "text", t("Masking settings"));'],
    ])
  }
  // The Library plugin is not part of the port, so #view-library never exists;
  // its sidebar sub-item observer would get null.
  if (rel === 'app.js') {
    const a = '  library: () => $("#view-library .lib-tabs"),\n'
    if (!src.includes(a)) throw new Error('app.js NAV_SUBS library patch anchor missing')
    src = patchUI(rel, src.replace(a, ''), [
      // The wrapper sets the localized document title once, after setLocale.
      ['const named = s.name || s.nameEnv;\n  if (web) document.title = named ? named + " · magpie" : "magpie";', ''],
      ['magpie.call(v, "open")', '__kgLocalizeSettings(v);\n  $&'],
      // Webviews can suspend the animation clock. Don't leave a dialog
      // transparent or retain a backdrop until the next compositor tick.
      ['  m.animate([{ ...veilOff(), offset: 0 }]', '  if (calm()) return;\n$&'],
      ['const moves = [\n    m.animate([veilOff()]', 'const moves = calm() ? [] : [\n    m.animate([veilOff()]'],
    ])
  }
  // translateStatic snapshots each [data-tt] title on its first run. Some
  // controls (#usageReload, the Refresh-every pick) get their title later
  // from their page, and an empty snapshot made every state reload clear it.
  // Leave a tooltip with nothing to snapshot alone until its page titles it.
  if (rel === 'i18n.js') {
    const a = 'function translateStatic() {\n  for (const e of document.querySelectorAll("[data-t]")) {'
    if (!src.includes(a)) throw new Error('i18n.js translateStatic patch anchor missing')
    src = src.replace(a, 'var __kgDynamicTitles = new WeakSet(); // Kettu: [data-tt] whose page sets the title later\n' + a)
    const b = '  for (const e of document.querySelectorAll("[data-tt]")) {\n    if (e.dataset.enTitle === undefined) e.dataset.enTitle = e.dataset.tt || e.title;'
    if (!src.includes(b)) throw new Error('i18n.js translateStatic data-tt patch anchor missing')
    src = src.replace(
      b,
      '  for (const e of document.querySelectorAll("[data-tt]")) {\n    if (__kgDynamicTitles.has(e)) continue;\n    if (e.dataset.enTitle === undefined) {\n      const src = e.dataset.tt || e.title;\n      if (!src) { __kgDynamicTitles.add(e); continue; }\n      e.dataset.enTitle = src;\n    }',
    )
  }
  return src
}

// ------------------------------------------------------------------- build
const collected = new Set()
const coreSources = new Map()
for (const rel of CORE_SCRIPTS) {
  let src = readText(rel)
  if (I18N_FILES.has(rel)) src = rel === 'i18n.js' ? trimMainI18n(src) : trimPluginI18n(src)
  if (rel === 'app.js') src = patchAppJs(src)
  src = patchCore(rel, src)
  src = patchModule(rel, src)
  src = rewriteImports(src, rel, collected)
  coreSources.set(rel, src)
}

// lazy module closure
const moduleSources = new Map()
const queue = [...collected]
const excludedModules = new Set()
while (queue.length) {
  const rel = queue.shift()
  if (moduleSources.has(rel) || excludedModules.has(rel)) continue
  if (EXCLUDE_MODULE_PATTERNS.some((re) => re.test(rel))) {
    excludedModules.add(rel)
    continue
  }
  let raw
  try {
    raw = readText(rel)
  } catch (e) {
    excludedModules.add(rel)
    continue
  }
  const deps = new Set()
  const wrapped = wrapModule(rel, patchModule(rel, raw), deps)
  moduleSources.set(rel, wrapped.code)
  for (const d of deps) if (!moduleSources.has(d) && !excludedModules.has(d)) queue.push(d)
}

const appHelpers = readRepo(RUNTIME_FILES.appHelpers)
// Stubs for top-level functions owned by excluded plugins (Library, OTel,
// Sessions…) that app.js's renderSettings reaches. Most draw nothing; libWay
// returns a row's children array, which callers spread.
const stubCode = STUB_FUNCTIONS.map((fn) => (fn === 'libWay' ? 'function libWay() { return []; }' : `function ${fn}() {}`)).join('\n')

// Expose upstream top-level functions that other scripts reach as window.X
const allCoreText = [...coreSources.values()].join('\n')
const declaredFns = new Set()
for (const m of allCoreText.matchAll(/^(?:async\s+)?function\s+([A-Za-z_$][\w$]*)\s*\(/gm)) declaredFns.add(m[1])
const referencedGlobals = new Set()
const scanText = allCoreText + '\n' + [...moduleSources.values()].join('\n')
for (const m of scanText.matchAll(/\b(?:window|self|globalThis)\.([A-Za-z_$][\w$]*)/g)) referencedGlobals.add(m[1])
const exposeNames = [...referencedGlobals].filter((n) => declaredFns.has(n)).sort()
for (const extra of ['show', 'load', 'paintTheme', 'setLocale', 'loadSettings', 'renderSettings', 'prefsKeep', 'applyPrefs']) {
  if (declaredFns.has(extra) && !exposeNames.includes(extra)) exposeNames.push(extra)
}
exposeNames.sort()
if (!declaredFns.has('show') || !declaredFns.has('load')) throw new Error('app.js: core globals missing')

const moduleDefsCode = [...moduleSources.entries()]
  .map(([rel, code]) => `__kgModDefs[${JSON.stringify(rel)}] = function (__kgExports) {\n${code}\n};`)
  .join('\n')

const appBody = `
${readRepo(RUNTIME_FILES.perf)}
${appHelpers}
var __kgModDefs = Object.create(null);
var __kgModCache = Object.create(null);
function __kgModLoad(name) {
  if (__kgModCache[name]) return __kgModCache[name];
  var def = __kgModDefs[name];
  if (!def) return undefined;
  var exp = __kgModCache[name] = Object.create(null);
  def(exp);
  // Upstream a top-level var is a window property, so a lazy module that
  // sets window.X and core code that reads bare X share one binding. Inside
  // this wrapper the var is function-scoped; carry the module's value over.
  if (window.NAV_SUB_IC !== undefined) NAV_SUB_IC = window.NAV_SUB_IC;
  return exp;
}
function __kgDep(name) {
  try { __kgModLoad(name); } catch (e) { if (window.console && window.console.warn) console.warn("[kettu-gateway] lazy dependency failed: " + name, e); }
}
function __kgImport(name) {
  try {
    name = String(name || "").replace(/^\\.\\//, "");
    if (!__kgModDefs[name]) return Promise.reject(new Error("module not bundled: " + name));
    return Promise.resolve(__kgModLoad(name));
  }
  catch (e) { return Promise.reject(e); }
}
${stubCode}
${moduleDefsCode}
${CORE_SCRIPTS.map((rel) => {
  // Install console labels after every plugin dictionary, before first setLocale.
  if (rel === 'app.js') return readRepo(ADAPT_FILES.extraI18n) + ';\n' + coreSources.get(rel)
  return coreSources.get(rel)
}).join(';\n')};
window.__kgAppEvents = {
  state: function () { loadBack(true); },
  usage: __kgUsageChanged,
  "plugin.install": function () { try { if (view === "plugins" && typeof window.loadPlugins === "function") window.loadPlugins(); } catch (e) {} },
  theme: function () { try { paintTheme(typeof themePicked !== "undefined" ? themePicked : undefined); } catch (e) {} },
  locale: function (loc) { try { setLocale(loc); } catch (e) {} }
};
return {
  exports: { ${exposeNames.map((n) => `${JSON.stringify(n)}: ${n}`).join(', ')} },
  afterBoot: function () {
${readRepo(ADAPT_FILES.start)}
  }
};
`

const guardCode = readRepo(RUNTIME_FILES.guard)
const bridgeCode = readRepo(RUNTIME_FILES.bridge)
const relocateCode = readRepo(RUNTIME_FILES.relocate)
const bootCode = readRepo(RUNTIME_FILES.boot)

const rawJs = `${guardCode};\n${bridgeCode};\n${relocateCode};\nwindow.__kgApp = function () {\n${appBody}\n};\n${bootCode};\nwindow.__kgBoot();\n`

// CSS
let cssRaw = STYLE_FILES.map((f) => patchCss(readText(f))).join('\n')
cssRaw += '\n' + THEME_FILES.map((f) => readRepo(f)).join('\n')
let cssOut
if (minifyMode === 'none') cssOut = cssRaw
else {
  const r = esbuild.transformSync(cssRaw, { loader: 'css', minify: true, legalComments: 'none' })
  cssOut = r.code
}

// JS minify
let jsOut
if (minifyMode === 'none') {
  jsOut = rawJs
} else if (minifyMode === 'esbuild') {
  const r = esbuild.transformSync(rawJs, { loader: 'js', minify: true, legalComments: 'none', target: 'es2020' })
  jsOut = r.code
} else {
  const r = await terser.minify(rawJs, {
    ecma: 2020,
    compress: { passes: 2, unsafe_arrows: true },
    mangle: { toplevel: false },
    format: { comments: false, ascii_only: false },
  })
  if (!r || typeof r.code !== 'string') throw new Error('terser produced no output')
  jsOut = r.code
}

// Inline-script safety: never let the bundle close its own <script> tag.
jsOut = jsOut.replace(/<\/script/gi, '<\\/script')

const bodyHtml = buildShellHtml(readText('index.html'))
const title = 'Kettu 网关'
let html = `<!doctype html>
<html lang="zh-CN" data-theme="dark">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<meta name="color-scheme" content="light dark">
<title>${title}</title>
<style>${cssOut}</style>
</head>
<body>
${bodyHtml}
<script>${jsOut}</script>
</body>
</html>
`

// The optional native styling pass sees the complete, already bundled page.
const nativeBuild = new URL('../ui/adapt/native-build.mjs', import.meta.url)
if (fs.existsSync(nativeBuild)) {
  const { transformNativeHtml } = await import(nativeBuild.href)
  html = transformNativeHtml(html)
  if (typeof html !== 'string') throw new Error('transformNativeHtml must return HTML synchronously')
}

fs.mkdirSync(outDir, { recursive: true })
const outFile = path.join(outDir, 'index.html')
fs.writeFileSync(outFile, html, 'utf8')

// ------------------------------------------------------------ size report
function dirSize(dir) {
  let total = 0
  for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
    const p = path.join(dir, e.name)
    if (e.isDirectory()) total += dirSize(p)
    else total += fs.statSync(p).size
  }
  return total
}
const totalBytes = dirSize(outDir)
const bytes = Buffer.byteLength(html, 'utf8')
const moduleBytes = [...moduleSources.values()].reduce((a, s) => a + s.length, 0)
console.log(`[ui-port] upstream ${UPSTREAM_REPO} @ ${UPSTREAM_COMMIT.slice(0, 8)}`)
console.log(`[ui-port] output ${path.relative(repoRoot, outFile)} (${bytes} bytes)`)
console.log(`[ui-port]   shell html ${Buffer.byteLength(bodyHtml)} B`)
console.log(`[ui-port]   css        ${Buffer.byteLength(cssOut)} B (${STYLE_FILES.length + THEME_FILES.length} files)`)
console.log(`[ui-port]   js         ${Buffer.byteLength(jsOut)} B (${CORE_SCRIPTS.length} core scripts, ${moduleSources.size} lazy modules, ${excludedModules.size} excluded)`)
console.log(`[ui-port]   minify     ${minifyMode}`)
console.log(`[ui-port]   dir total  ${totalBytes} B / limit ${SIZE_LIMIT} B`)
if (totalBytes > SIZE_LIMIT) {
  console.error(`[ui-port] FAIL: plugin/sh.kettu/ui exceeds the ${SIZE_LIMIT} byte budget by ${totalBytes - SIZE_LIMIT} bytes`)
  process.exit(3)
}
console.log(`[ui-port] ok: ${totalBytes} B, ${SIZE_LIMIT - totalBytes} B headroom`)

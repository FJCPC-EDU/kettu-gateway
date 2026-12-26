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
  GOLDEN_FILE,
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

function trimMainI18n(src) {
  const start = src.indexOf('const I18N = {')
  if (start < 0) throw new Error('i18n.js: const I18N not found')
  const open = src.indexOf('{', start)
  const close = findMatching(src, open)
  if (close < 0) throw new Error('i18n.js: I18N object does not close')
  const body = src.slice(open, close + 1)
  const zh = extractZhBlock(body)
  if (!zh) throw new Error('i18n.js: zh block not found')
  return src.slice(0, start) + 'const I18N = {\n  zh: ' + zh + '\n};' + src.slice(close + 1)
}

function trimPluginI18n(src) {
  const call = src.indexOf('magpie.strings(')
  if (call < 0) throw new Error('plugin i18n: magpie.strings not found')
  const open = src.indexOf('{', call)
  const close = findMatching(src, open)
  if (close < 0) throw new Error('plugin i18n: strings object does not close')
  const zh = extractZhBlock(src.slice(open, close + 1))
  if (!zh) throw new Error('plugin i18n: zh block not found')
  return src.slice(0, call) + 'magpie.strings({\n  zh: ' + zh + '\n});\n'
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

function patchModule(rel, src) {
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
    ])
  }
  if (rel === 'context.js') {
    src = patchUI(rel, src, [['const json = JSON.stringify([data, (state.clients', 'const json = JSON.stringify([locale, data, (state.clients']])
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
  state: function () { try { load(true); } catch (e) {} },
  usage: function () { try { if (view === "usage" && window.magpie) magpie.call("usage", "refresh", true); } catch (e) {} },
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
const goldenRaw = fs.existsSync(path.join(repoRoot, GOLDEN_FILE)) ? readRepo(GOLDEN_FILE) : '{}'

const rawJs = `${guardCode};\nwindow.__KG_GOLDEN = ${goldenRaw};\n${bridgeCode};\n${relocateCode};\nwindow.__kgApp = function () {\n${appBody}\n};\n${bootCode};\nwindow.__kgBoot();\n`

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
const html = `<!doctype html>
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

import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import vm from 'node:vm'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const htmlPath = path.resolve(__dirname, '..', 'sh.kettu', 'ui', 'index.html')
const html = fs.readFileSync(htmlPath, 'utf8')
const scriptMatch = html.match(/<script>([\s\S]*?)<\/script>/i)
const scriptCode = scriptMatch[1]

// ==================== Minimal fake DOM for exercising the Tier 1 UI script ====================
function createFakeDom() {
  let doc = null
  // Counts DOM mutations (attribute/text/class/hidden writes and tree edits) so tests can
  // assert that hidden pages perform zero DOM writes for live events.
  const bump = () => { if (doc && typeof doc._writes === 'number') doc._writes++ }
  class FakeNode {
    constructor() {
      this.nodeType = 0
      this.childNodes = []
      this.parentNode = null
    }
    appendChild(child) {
      bump()
      if (child.parentNode) child.parentNode.removeChild(child)
      child.parentNode = this
      this.childNodes.push(child)
      return child
    }
    insertBefore(newNode, ref) {
      bump()
      if (ref === null || ref === undefined) return this.appendChild(newNode)
      if (ref.parentNode !== this) throw new Error('insertBefore: ref not a child')
      if (newNode.parentNode) newNode.parentNode.removeChild(newNode)
      const idx = this.childNodes.indexOf(ref)
      if (idx < 0) throw new Error('insertBefore: ref missing')
      this.childNodes.splice(idx, 0, newNode)
      newNode.parentNode = this
      return newNode
    }
    removeChild(child) {
      bump()
      const idx = this.childNodes.indexOf(child)
      if (idx < 0) throw new Error('removeChild: not a child')
      this.childNodes.splice(idx, 1)
      child.parentNode = null
      if (doc && doc._isActiveInside(child)) doc.activeElement = doc.body
      return child
    }
    replaceChild(newNode, oldNode) {
      bump()
      const idx = this.childNodes.indexOf(oldNode)
      if (idx < 0) throw new Error('replaceChild: old not a child')
      if (newNode.parentNode) newNode.parentNode.removeChild(newNode)
      this.childNodes.splice(idx, 1, newNode)
      newNode.parentNode = this
      oldNode.parentNode = null
      if (doc && doc._isActiveInside(oldNode)) doc.activeElement = doc.body
      return oldNode
    }
    get firstChild() { return this.childNodes.length ? this.childNodes[0] : null }
    get lastChild() { return this.childNodes.length ? this.childNodes[this.childNodes.length - 1] : null }
    get children() { return this.childNodes.filter((n) => n.nodeType === 1) }
    remove() { if (this.parentNode) this.parentNode.removeChild(this) }
    contains(node) {
      let cur = node
      while (cur) { if (cur === this) return true; cur = cur.parentNode }
      return false
    }
  }
  class FakeText extends FakeNode {
    constructor(data) {
      super()
      this.nodeType = 3
      this.data = String(data)
    }
    get textContent() { return this.data }
    set textContent(v) { bump(); this.data = String(v == null ? '' : v) }
  }
  class FakeElement extends FakeNode {
    constructor(tag) {
      super()
      this.nodeType = 1
      this.tagName = String(tag).toUpperCase()
      this._attrs = Object.create(null)
      this.style = {}
      this._listeners = Object.create(null)
      this.checked = false
      this.disabled = false
      this.value = ''
      this.scrollTop = 0
    }
    get className() { return this._attrs['class'] || '' }
    set className(v) { bump(); if (v === '' || v == null) delete this._attrs['class']; else this._attrs['class'] = String(v) }
    get id() { return this._attrs['id'] || '' }
    set id(v) { bump(); this._attrs['id'] = String(v) }
    get title() { return this._attrs['title'] || '' }
    set title(v) { bump(); this._attrs['title'] = String(v) }
    get placeholder() { return this._attrs['placeholder'] || '' }
    set placeholder(v) { bump(); this._attrs['placeholder'] = String(v) }
    get type() { return this._attrs['type'] || '' }
    set type(v) { bump(); this._attrs['type'] = String(v) }
    get hidden() { return Object.prototype.hasOwnProperty.call(this._attrs, 'hidden') }
    set hidden(v) { bump(); if (v) this._attrs['hidden'] = ''; else delete this._attrs['hidden'] }
    get textContent() {
      let out = ''
      for (const c of this.childNodes) out += c.textContent
      return out
    }
    set textContent(v) {
      bump()
      this.childNodes.forEach((c) => { c.parentNode = null })
      this.childNodes = []
      const s = v == null ? '' : String(v)
      if (s !== '') {
        const txt = new FakeText(s)
        txt.parentNode = this
        this.childNodes.push(txt)
      }
    }
    setAttribute(name, value) { bump(); this._attrs[String(name)] = String(value) }
    getAttribute(name) {
      const k = String(name)
      return Object.prototype.hasOwnProperty.call(this._attrs, k) ? this._attrs[k] : null
    }
    removeAttribute(name) { bump(); delete this._attrs[String(name)] }
    addEventListener(type, fn) {
      const k = String(type)
      if (!this._listeners[k]) this._listeners[k] = []
      this._listeners[k].push(fn)
    }
    removeEventListener(type, fn) {
      const list = this._listeners[String(type)]
      if (!list) return
      const i = list.indexOf(fn)
      if (i >= 0) list.splice(i, 1)
    }
    dispatchEvent(evt) {
      const e = evt || {}
      if (!e.type) throw new Error('dispatchEvent requires type')
      if (!e.target) e.target = this
      e.currentTarget = this
      if (!e.preventDefault) e.preventDefault = function () {}
      if (!e.stopPropagation) e.stopPropagation = function () {}
      const list = (this._listeners[e.type] || []).slice()
      for (const fn of list) fn.call(this, e)
      return true
    }
    focus() { if (doc) doc.activeElement = this }
    blur() { if (doc && doc.activeElement === this) doc.activeElement = doc.body }
    setSelectionRange() {}
    scrollIntoView() {}
    click() { this.dispatchEvent({ type: 'click', target: this }) }
  }
  class FakeDocument extends FakeNode {
    constructor() {
      super()
      this.nodeType = 9
      doc = this
      this._writes = 0
      this.documentElement = new FakeElement('html')
      this.documentElement.parentNode = this
      this.childNodes.push(this.documentElement)
      this.head = new FakeElement('head')
      this.body = new FakeElement('body')
      this.documentElement.appendChild(this.head)
      this.documentElement.appendChild(this.body)
      this.activeElement = null
      this.hidden = false
      this._docListeners = Object.create(null)
    }
    createElement(tag) { return new FakeElement(tag) }
    createElementNS(ns, tag) { const el = new FakeElement(tag); el._ns = ns; return el }
    createTextNode(text) { return new FakeText(text) }
    _isActiveInside(node) { return this.activeElement && node.contains && node.contains(this.activeElement) }
    getElementById(id) {
      let found = null
      const walk = (n) => {
        if (found) return
        if (n.nodeType === 1 && n.getAttribute('id') === id) { found = n; return }
        for (const c of n.childNodes) walk(c)
      }
      walk(this.documentElement)
      return found
    }
    addEventListener(type, fn) {
      const k = String(type)
      if (!this._docListeners[k]) this._docListeners[k] = []
      this._docListeners[k].push(fn)
    }
    removeEventListener(type, fn) {
      const list = this._docListeners[String(type)]
      if (!list) return
      const i = list.indexOf(fn)
      if (i >= 0) list.splice(i, 1)
    }
    dispatchEvent(evt) {
      const list = (this._docListeners[evt.type] || []).slice()
      for (const fn of list) fn.call(this, evt)
      return true
    }
  }
  const document = new FakeDocument()
  const root = document.createElement('div')
  root.id = 'root'
  document.body.appendChild(root)
  const clipboard = []
  const sandbox = {
    document,
    Node: FakeNode,
    console,
    navigator: { language: 'zh-CN', clipboard: { writeText: (t) => { clipboard.push(String(t)); return Promise.resolve() } } },
    matchMedia: () => ({ matches: false, addEventListener() {}, addListener() {} }),
    URL,
    btoa: (s) => Buffer.from(String(s), 'binary').toString('base64'),
    atob: (s) => Buffer.from(String(s), 'base64').toString('binary'),
    open: () => {},
    setTimeout: (fn, ms, ...args) => { const t = setTimeout(fn, ms, ...args); if (t.unref) t.unref(); return t },
    clearTimeout,
    setInterval: (fn, ms, ...args) => { const t = setInterval(fn, ms, ...args); if (t.unref) t.unref(); return t },
    clearInterval
  }
  sandbox.window = sandbox
  sandbox.globalThis = sandbox
  vm.createContext(sandbox)
  new vm.Script(scriptCode, { filename: 'index.html' }).runInContext(sandbox)
  return { sandbox, document, root, clipboard }
}

function walk(node, out = []) {
  if (!node) return out
  if (node.nodeType === 1) out.push(node)
  for (const c of node.childNodes) walk(c, out)
  return out
}
function hasClass(el, cls) {
  return (' ' + ((el && el.className) || '') + ' ').indexOf(' ' + cls + ' ') >= 0
}
function findAll(root, pred) { return walk(root).filter(pred) }
function findByClass(root, cls) { return walk(root).find((el) => hasClass(el, cls)) || null }
function findAllByClass(root, cls) { return walk(root).filter((el) => hasClass(el, cls)) }
function fire(el, type, init = {}) {
  if (!el) throw new Error('fire: element not found (' + type + ')')
  el.dispatchEvent(Object.assign({ type, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {} }, init))
}
function click(el) { fire(el, 'click') }
function typeInput(el, value, extra = {}) { el.value = value; fire(el, 'input', extra) }
function sleep(ms) { return new Promise((r) => setTimeout(r, ms)) }
async function waitFor(fn, label, timeout = 2500) {
  const t0 = Date.now()
  while (Date.now() - t0 < timeout) {
    const v = fn()
    if (v) return v
    await sleep(10)
  }
  throw new Error('waitFor timeout: ' + label)
}
function countNodes(node) {
  let c = 1
  for (const ch of node.childNodes) c += countNodes(ch)
  return c
}

// ==================== Tests ====================
test('UI rendering architecture is incremental and CSP-safe (static constraints)', () => {
  const code = scriptCode
  // render() must never clear & rebuild the whole app; the persistent shell is appended once
  assert.ok(!/function render\(\)\s*\{[\s\S]{0,120}?clearNode\(rootEl\)/.test(code), 'render() must not clear rootEl')
  assert.equal((code.match(/clearNode\(rootEl\)/g) || []).length, 0, 'rootEl is never cleared/rebuilt')
  assert.match(code, /function buildShell\(\)[\s\S]*?rootEl\.appendChild\(dom\.shell\)/)
  assert.match(code, /function render\(\) \{\s*if \(isDocHidden\(\)\) return;\s*updateSidebar\(\);\s*syncPage\(\);\s*syncModal\(\);\s*\}/)

  // Persistent shell + regional updaters exist
  for (const fn of ['updateSidebar', 'syncPage', 'syncModal', 'refreshProviderCard', 'appendEntry', 'applyFilter', 'bindImeSafeInput', 'rebuildModalContent']) {
    assert.ok(new RegExp('function ' + fn + '\\(').test(code), `missing regional updater ${fn}`)
  }

  // Catalog search never calls the full render path and filters by toggling tile nodes
  assert.match(code, /bindImeSafeInput\(searchInput, function \(val\) \{\s*state\.catalogQuery = val;\s*applyFilter\(\);/)
  assert.ok(!/catalogQuery\s*=\s*e\.target\.value;\s*render\(\)/.test(code), 'catalog search must not call render()')
  assert.match(code, /function applyFilter\(\)[\s\S]*?setHidden\(e\.node, !match\)/)

  // Logs stream appends rows incrementally; no per-entry full render from the event handler
  assert.match(code, /function pushLogEntry\(entry\)[\s\S]*?if \(isDocHidden\(\)\) return;[\s\S]*?dom\.pageCtrl\.appendEntry\(entry, trimmed\)/)
  assert.ok(!/state\.page === 'logs' && !state\.logFilter\.paused\) render\(\)/.test(code), 'log push must not render the page')

  // Hidden page defers DOM work; catalog hints mask secrets and search lowercases only the index
  assert.match(code, /function updateSidebar\(\) \{\s*if \(!dom\.side \|\| !dom\.side\.sidebar\) return;\s*if \(isDocHidden\(\)\) return;/)
  assert.match(code, /function flushAfterHidden\(\)[\s\S]*?render\(\);[\s\S]*?flushPendingToasts\(\);/)
  assert.ok(!code.includes('setText(smartSub, raw)'), 'smart hint must not echo the raw/lower-cased query')
  assert.ok(code.includes('maskUrlForHint(typed)') && code.includes("t('smartKeyTitle')"), 'smart hint uses masked key/url display')
  assert.match(code, /function smartPrefill\(q\)[\s\S]*?var kind = smartKindOf\(q\);[\s\S]*?apiKey: q/)

  // Modal host is created in exactly one place (separate from the page tree)
  assert.equal((code.match(/kg-modal-host/g) || []).length, 1, 'modal host has a single creation site')

  // IME-safe input, visibility-aware polling, no legacy focus-restore rebuild
  assert.ok(code.includes('compositionstart') && code.includes('compositionend'), 'IME composition guarded')
  assert.match(code, /document\.addEventListener\('visibilitychange'/)
  assert.ok(code.includes('if (document.hidden) return;'), 'polling paused while document is hidden')
  assert.ok(!code.includes('data-focus-id'), 'legacy focus-restore full rerender removed')
})

test('catalog search keeps its container, input and tile nodes stable across rapid input', async () => {
  const { sandbox, document, root } = createFakeDom()
  const probe = sandbox.__kgProbe
  assert.ok(probe, 'mock probe available in preview mode')
  await waitFor(() => probe.state.upstreams.length === 4, 'mock data load')

  const shell = findByClass(root, 'shell')
  const sidebar = findByClass(root, 'sidebar')
  assert.ok(shell && sidebar)

  const addBtn = findAll(root, (el) => el.tagName === 'BUTTON' && hasClass(el, 'btn-primary') && el.parentNode && hasClass(el.parentNode, 'page-actions'))[0]
  assert.ok(addBtn, 'add provider button')
  click(addBtn)
  const cat = probe.getCatalog()
  assert.ok(cat, 'catalog controller built')
  assert.ok(cat.entries.length >= 80, '>= 80 preset tiles')

  const catRoot = cat.el
  const input = cat.input
  const firstTile = cat.entries[0].node
  const nodesAtOpen = countNodes(root)
  input.focus()

  // 20 rapid characters
  let q = ''
  for (const ch of 'openai deepseek gpt ') {
    q += ch
    typeInput(input, q, { isComposing: false })
  }
  assert.equal(input.value, 'openai deepseek gpt ')
  assert.equal(document.activeElement, input, 'search input keeps focus')
  assert.strictEqual(probe.getCatalog().el, catRoot, 'catalog container not rebuilt')
  assert.strictEqual(probe.getCatalog().input, input, 'search input not rebuilt')
  assert.strictEqual(cat.entries[0].node, firstTile, 'tile nodes reused')
  assert.equal(countNodes(root), nodesAtOpen, 'no DOM churn during typing')

  // Filtering toggles visibility without replacing nodes
  typeInput(input, 'deepseek')
  const visible = cat.entries.filter((e) => !e.node.hidden)
  assert.ok(visible.length > 0 && visible.length < cat.entries.length, 'filter narrows visible tiles')
  assert.ok(visible.some((e) => e.node.textContent.indexOf('DeepSeek') >= 0), 'DeepSeek tile visible')
  assert.ok(!visible.some((e) => e.node.textContent.indexOf('OpenAI') >= 0), 'non-matching tiles hidden')
  const vendorSection = cat.sections.find((s) => s.id === 'vendor')
  assert.match(vendorSection.countEl.textContent, new RegExp('^' + visible.filter((e) => e.section.id === 'vendor').length + ' '))

  // No-match empty state + smart URL banner
  typeInput(input, 'zzzzzz-no-match')
  assert.equal(cat.entries.filter((e) => !e.node.hidden).length, 0, 'no tiles visible')
  const emptyEl = findByClass(catRoot, 'empty')
  assert.equal(emptyEl.hidden, false, 'empty state shown')
  typeInput(input, 'https://api.example.com/v1')
  const smartBanner = findByClass(catRoot, 'smart-banner')
  assert.equal(smartBanner.hidden, false, 'smart URL banner shown')
  assert.equal(findByClass(catRoot, 'empty').hidden, true, 'empty state hidden when smart banner shows')

  // IME composition: intermediate composing input events do not filter until composition ends
  input.value = 'kimi'
  fire(input, 'compositionstart')
  fire(input, 'input', { isComposing: true })
  assert.equal(probe.state.catalogQuery, 'https://api.example.com/v1', 'query unchanged while composing')
  fire(input, 'compositionend')
  assert.equal(probe.state.catalogQuery, 'kimi', 'query applied on compositionend')
  typeInput(input, '')
  assert.equal(cat.entries.filter((e) => e.node.hidden).length, 0, 'clearing restores all tiles')

  // Open editor from catalog tile: modal lives in its own host; page/catalog stay untouched
  const openaiTile = cat.entries.find((e) => e.node.textContent.indexOf('OpenAI') >= 0 && hasClass(e.node, 'preset-tile'))
  click(openaiTile.node)
  const modalHost = document.getElementById('kg-modal-host')
  assert.ok(modalHost, 'modal host created')
  const modal = findByClass(modalHost, 'modal')
  const nameInput = findAll(modal, (el) => el.tagName === 'INPUT' && el.getAttribute('placeholder') === 'My Provider')[0]
  nameInput.focus()
  typeInput(nameInput, 'My OpenAI')
  assert.strictEqual(findByClass(document.getElementById('kg-modal-host'), 'modal'), modal, 'modal node stable while typing name')
  assert.strictEqual(probe.getCatalog().el, catRoot, 'catalog untouched under modal')
  fire(modal.parentNode, 'click') // backdrop click closes
  assert.equal(document.getElementById('kg-modal-host'), null, 'modal host removed on close')
  assert.strictEqual(probe.getCatalog().el, catRoot, 'catalog still mounted after closing modal')

  // Back to provider list: shell and sidebar stay the same nodes
  click(findAll(catRoot, (el) => el.tagName === 'BUTTON' && hasClass(el, 'btn'))[0])
  assert.equal(findByClass(root, 'catalog'), null, 'catalog unmounted')
  assert.ok(findByClass(root, 'up-card'), 'provider list mounted')
  assert.strictEqual(findByClass(root, 'shell'), shell, 'shell node stable across views')
  assert.strictEqual(findByClass(root, 'sidebar'), sidebar, 'sidebar node never rebuilt')
})

test('live logs append, filter and expand incrementally (no full-page rebuild per entry)', async () => {
  const { sandbox, document, root } = createFakeDom()
  const probe = sandbox.__kgProbe
  await waitFor(() => probe.state.logs.length === 3, 'mock logs load')
  const shell = findByClass(root, 'shell')
  const sidebar = findByClass(root, 'sidebar')

  // Navigate to logs page
  const navBtn = findAllByClass(findByClass(root, 'side-nav'), 'nav-item')[4]
  click(navBtn)
  assert.ok(findByClass(root, 'logs-box'), 'logs page mounted')
  const rowsBefore = findAll(root, (el) => hasClass(el, 'log-row-wrap'))
  assert.equal(rowsBefore.length, 3)
  const firstRowNode = rowsBefore[0]
  const boxNode = findByClass(root, 'logs-box')

  // 50 pushed entries: nodes appended, original row preserved, list container untouched
  const baseTs = Date.now()
  for (let i = 0; i < 50; i++) {
    probe.pushLog({
      id: 'perf-' + i, ts: baseTs + i * 200, level: i % 7 === 0 ? 'error' : (i % 5 === 0 ? 'warn' : 'info'),
      kind: i % 3 === 0 ? 'failover' : 'route', requestId: 'perf-req-' + i,
      model: i % 2 === 0 ? 'group/main' : 'openai/gpt', inProtocol: 'anthropic', outProtocol: 'chat',
      latencyMs: 100 + i, tokens: { input: 100, output: 20, total: 120 },
      decision: { strategy: 'smart', selected: 'openai/gpt', attempts: [{ target: 'openai/gpt', accountId: '', status: 200, latencyMs: 120, error: '', outcome: 'ok' }] },
      message: 'perf message ' + i
    })
  }
  assert.equal(probe.state.logs.length, 53)
  const rowsAfter = findAll(root, (el) => hasClass(el, 'log-row-wrap'))
  assert.equal(rowsAfter.length, 53, 'one row node appended per entry')
  assert.strictEqual(findByClass(root, 'logs-box'), boxNode, 'logs list container not rebuilt')
  assert.ok(root.contains(firstRowNode), 'previously rendered row node reused, not replaced')
  const newestRow = findAll(root, (el) => hasClass(el, 'log-row-main'))[0]
  assert.ok(newestRow.textContent.indexOf('perf message 49') >= 0, 'newest entry rendered at top')

  // Filtering toggles existing nodes instead of rebuilding them
  const search = findAll(root, (el) => el.getAttribute('data-role') === 'log-search')[0]
  const rowRefsBefore = findAll(root, (el) => hasClass(el, 'log-row-wrap'))
  typeInput(search, 'perf message 1')
  const rowRefsAfter = findAll(root, (el) => hasClass(el, 'log-row-wrap'))
  assert.equal(rowRefsAfter.length, rowRefsBefore.length, 'filter does not rebuild rows')
  assert.ok(rowRefsAfter.every((n, i) => n === rowRefsBefore[i]), 'row node identities preserved while filtering')
  const visRows = rowRefsAfter.filter((n) => !n.hidden)
  assert.ok(visRows.length > 0 && visRows.length < rowRefsAfter.length, 'filter hides non-matching rows')
  typeInput(search, '')
  assert.equal(rowRefsAfter.filter((n) => !n.hidden).length, rowRefsAfter.length, 'clearing filter shows all rows')

  // Expand / collapse updates a single row
  const mainRows = findAll(root, (el) => hasClass(el, 'log-row-main'))
  click(mainRows[0])
  assert.ok(findByClass(root, 'log-detail'), 'detail expanded')
  assert.equal(mainRows.filter((r) => hasClass(r, 'open')).length, 1, 'only one row open')
  click(mainRows[0])
  assert.equal(findByClass(root, 'log-detail'), null, 'detail collapsed')

  // Paused: new pushes do not touch the DOM until resumed; resume rebuilds once
  const pauseBtn = findAll(root, (el) => el.tagName === 'BUTTON' && el.textContent.indexOf('实时追加') >= 0)[0]
  click(pauseBtn)
  assert.equal(probe.state.logFilter.paused, true)
  const countWhilePaused = findAll(root, (el) => hasClass(el, 'log-row-wrap')).length
  probe.pushLog({ id: 'paused-1', ts: Date.now(), level: 'info', kind: 'route', model: 'm', message: 'while paused' })
  assert.equal(findAll(root, (el) => hasClass(el, 'log-row-wrap')).length, countWhilePaused, 'no DOM writes while paused')
  const resumeBtn = findAll(root, (el) => el.tagName === 'BUTTON' && el.textContent.indexOf('已暂停') >= 0)[0]
  click(resumeBtn)
  assert.equal(findAll(root, (el) => hasClass(el, 'log-row-wrap')).length, countWhilePaused + 1, 'resume syncs pending entries')

  assert.strictEqual(findByClass(root, 'shell'), shell, 'shell node stable on logs page')
  assert.strictEqual(findByClass(root, 'sidebar'), sidebar, 'sidebar node stable on logs page')
})

test('hidden document defers live log and state DOM writes, resumes once and keeps paused rows frozen', async () => {
  const { sandbox, document, root } = createFakeDom()
  const probe = sandbox.__kgProbe
  await waitFor(() => probe.state.logs.length === 3 && probe.state.upstreams.length === 4 && !probe.state.loading, 'mock data load')

  // Navigate to logs page so row state is mounted.
  click(findAllByClass(findByClass(root, 'side-nav'), 'nav-item')[4])
  assert.ok(findByClass(root, 'logs-box'), 'logs page mounted')
  assert.equal(findAll(root, (el) => hasClass(el, 'log-row-wrap')).length, 3)

  // ---- Phase 1: hidden page with 250 log events + multiple state pushes ----
  document.hidden = true
  document.dispatchEvent({ type: 'visibilitychange' })
  assert.ok(hasClass(document.body, 'kg-doc-hidden'), 'hidden class applied')
  document._writes = 0
  const baseTs = Date.now()
  for (let i = 0; i < 250; i++) {
    probe.pushLog({
      id: 'hid-' + i, ts: baseTs + i, level: i % 9 === 0 ? 'error' : 'info', kind: i % 2 ? 'failover' : 'route',
      model: i % 2 ? 'group/main' : 'openai/gpt', requestId: 'hid-req-' + i, inProtocol: 'anthropic', outProtocol: 'chat',
      latencyMs: 100 + i, tokens: { input: 10, output: 5, total: 15 }, message: 'hidden log ' + i
    })
  }
  for (let s = 0; s < 8; s++) probe.pushState({ running: s % 2 === 1, port: 18500 + s, lanEnabled: false, corsOrigins: [] })
  assert.equal(document._writes, 0, 'zero DOM writes while hidden')
  assert.equal(probe.state.logs.length, 200, 'log ring buffer capped at 200 while hidden')
  assert.equal(probe.state.status.port, 18507, 'latest gateway state retained')
  // Data window is newest 200, contiguous and unique (hid-249 down to hid-50).
  const expectedIds = []
  for (let i = 249; i >= 50; i--) expectedIds.push('hid-' + i)
  assert.deepEqual(Array.from(probe.state.logs, (e) => e.id), expectedIds, 'retained window has no duplicates or gaps')
  // DOM is untouched while hidden (still the original 3 rows).
  assert.equal(findAll(root, (el) => hasClass(el, 'log-row-wrap')).length, 3, 'row DOM unchanged during hidden events')

  // Resume: one sync applies latest state and rebuilds exactly 200 rows.
  document.hidden = false
  document.dispatchEvent({ type: 'visibilitychange' })
  assert.ok(!hasClass(document.body, 'kg-doc-hidden'), 'hidden class removed')
  const rowsAfter = findAll(root, (el) => hasClass(el, 'log-row-wrap'))
  assert.equal(rowsAfter.length, 200, 'resume renders exactly 200 rows')
  const ctrl = probe.getPageCtrl()
  assert.equal(ctrl.kind, 'logs')
  const map = ctrl.rowsMap()
  assert.equal(Object.keys(map).length, 200)
  assert.equal(new Set(Object.keys(map)).size, 200, 'no duplicate rows')
  for (let i = 50; i <= 249; i++) assert.ok(map['hid-' + i], 'missing row hid-' + i)
  assert.equal(map['hid-49'], undefined, 'trimmed row not rendered')
  assert.ok(rowsAfter[0].textContent.includes('hidden log 249'), 'newest row at top')
  assert.ok(rowsAfter[rowsAfter.length - 1].textContent.includes('hidden log 50'), 'oldest retained row at bottom')
  assert.equal(findByClass(root, 'port-pill').textContent, ':18507', 'sidebar port synced on resume')
  assert.ok(!hasClass(findByClass(root, 'status-lamp'), 'off'), 'sidebar running state synced on resume')

  // ---- Phase 2: hidden resume preserves search text, focus, expansion and modal-free input state ----
  const search = findAll(root, (el) => el.getAttribute('data-role') === 'log-search')[0]
  typeInput(search, 'HIDDEN LOG')
  assert.equal(findAll(root, (el) => hasClass(el, 'log-row-wrap') && !el.hidden).length, 200, 'case-insensitive search matches old rows')
  const newestMain = findAll(root, (el) => hasClass(el, 'log-row-main'))[0]
  click(newestMain)
  assert.equal(probe.state.expandedLogId, 'hid-249', 'row expanded before hiding')
  search.focus()
  document.hidden = true
  document.dispatchEvent({ type: 'visibilitychange' })
  document._writes = 0
  for (let i = 0; i < 10; i++) {
    probe.pushLog({
      id: 'x-' + i, ts: baseTs + 1000 + i, level: 'info', kind: 'route', model: 'openai/gpt',
      requestId: 'x-req-' + i, message: 'KeepCase log ' + i
    })
  }
  probe.pushState({ running: true, port: 18510, lanEnabled: false, corsOrigins: [] })
  assert.equal(document._writes, 0, 'zero DOM writes on second hidden window')
  assert.equal(probe.state.logs.length, 200)
  document.hidden = false
  document.dispatchEvent({ type: 'visibilitychange' })
  const searchAfter = findAll(root, (el) => el.getAttribute('data-role') === 'log-search')[0]
  assert.strictEqual(searchAfter, search, 'log search input node stable')
  assert.equal(searchAfter.value, 'HIDDEN LOG', 'search input value preserved')
  assert.equal(document.activeElement, search, 'search input focus preserved')
  const rowsAfter2 = findAll(root, (el) => hasClass(el, 'log-row-wrap'))
  assert.equal(rowsAfter2.length, 200)
  assert.equal(rowsAfter2.filter((w) => !w.hidden).length, 190, 'new non-matching rows hidden by existing filter')
  const ctrl2 = probe.getPageCtrl()
  const map2 = ctrl2.rowsMap()
  assert.equal(probe.state.expandedLogId, 'hid-249', 'expanded row id preserved')
  assert.ok(map2['hid-249'] && map2['hid-249'].expanded, 'existing expanded row still open')
  assert.ok(findByClass(map2['hid-249'].wrap, 'log-detail'), 'expanded detail survives resume')
  assert.equal(map2['hid-249'].wrap.hidden, false, 'matching expanded row remains visible')
  assert.ok(map2['hid-60'] && map2['hid-59'] === undefined, 'window trimmed 10 oldest entries')
  assert.ok(map2['x-9'] && map2['x-0'], 'new entries retained in data and rows')
  assert.equal(map2['x-9'].wrap.hidden, true, 'non-matching new row filtered')

  // ---- Phase 3: paused list stays frozen across hidden events until explicitly resumed ----
  typeInput(search, '')
  assert.equal(findAll(root, (el) => hasClass(el, 'log-row-wrap') && !el.hidden).length, 200, 'clearing filter shows all')
  const pauseBtn = findAll(root, (el) => el.tagName === 'BUTTON' && el.textContent.indexOf('实时追加') >= 0)[0]
  click(pauseBtn)
  assert.equal(probe.state.logFilter.paused, true, 'logs paused')
  const frozenRow = probe.getPageCtrl().rowsMap()['x-9'].wrap
  document.hidden = true
  document.dispatchEvent({ type: 'visibilitychange' })
  document._writes = 0
  for (let i = 0; i < 30; i++) {
    probe.pushLog({ id: 'p-' + i, ts: baseTs + 2000 + i, level: 'warn', kind: 'route', model: 'm', requestId: 'p-req-' + i, message: 'paused hidden ' + i })
  }
  probe.pushState({ running: true, port: 18511, lanEnabled: false, corsOrigins: [] })
  assert.equal(document._writes, 0, 'zero DOM writes while paused and hidden')
  assert.equal(probe.state.logs.length, 200)
  document.hidden = false
  document.dispatchEvent({ type: 'visibilitychange' })
  assert.equal(probe.state.logFilter.paused, true, 'still paused after resume')
  const ctrl3 = probe.getPageCtrl()
  assert.equal(findAll(root, (el) => hasClass(el, 'log-row-wrap')).length, 200, 'paused rows stay frozen')
  assert.strictEqual(ctrl3.rowsMap()['x-9'].wrap, frozenRow, 'frozen row node untouched on resume')
  assert.equal(ctrl3.rowsMap()['p-29'], undefined, 'hidden entries not shown while paused')
  assert.ok(ctrl3.rowsMap()['hid-60'], 'frozen snapshot keeps older rows')
  // Explicit resume rebuilds once from the latest 200-entry buffer.
  const resumeBtn = findAll(root, (el) => el.tagName === 'BUTTON' && el.textContent.indexOf('已暂停') >= 0)[0]
  click(resumeBtn)
  assert.equal(probe.state.logFilter.paused, false)
  const rowsAfterResume = findAll(root, (el) => hasClass(el, 'log-row-wrap'))
  assert.equal(rowsAfterResume.length, 200)
  const map4 = probe.getPageCtrl().rowsMap()
  assert.ok(map4['p-29'] && map4['p-0'] && map4['hid-249'], 'resume shows latest buffer')
  assert.equal(map4['p-30'], undefined)
  assert.ok(map4['hid-90'] && map4['hid-89'] === undefined, 'oldest 30 trimmed from 200-entry buffer')
})

test('hidden document keeps open modal, catalog and focused input state across deferred sync', async () => {
  const { sandbox, document, root } = createFakeDom()
  const probe = sandbox.__kgProbe
  await waitFor(() => probe.state.upstreams.length === 4 && !probe.state.loading, 'mock data load')
  const addBtn = findAll(root, (el) => el.tagName === 'BUTTON' && hasClass(el, 'btn-primary') && el.parentNode && hasClass(el.parentNode, 'page-actions'))[0]
  click(addBtn)
  const cat = probe.getCatalog()
  assert.ok(cat && cat.entries.length >= 80)
  const catRoot = cat.el
  const search = cat.input
  search.focus()
  typeInput(search, 'openai')
  const openaiTile = cat.entries.find((e) => hasClass(e.node, 'preset-tile') && e.node.textContent.indexOf('OpenAI') >= 0)
  assert.ok(openaiTile)
  click(openaiTile.node)
  const modalHost = document.getElementById('kg-modal-host')
  assert.ok(modalHost)
  const modal = findByClass(modalHost, 'modal')
  assert.ok(modal)
  const nameInput = findAll(modal, (el) => el.tagName === 'INPUT' && el.getAttribute('placeholder') === 'My Provider')[0]
  assert.ok(nameInput)
  nameInput.focus()
  typeInput(nameInput, 'Case Keep Name')
  assert.equal(document.activeElement, nameInput)

  // Hide and push state/log events; nothing may touch the DOM.
  document.hidden = true
  document.dispatchEvent({ type: 'visibilitychange' })
  document._writes = 0
  for (let i = 0; i < 5; i++) probe.pushState({ running: i % 2 === 0, port: 18600 + i, lanEnabled: false, corsOrigins: [] })
  for (let i = 0; i < 10; i++) probe.pushLog({ id: 'm-' + i, ts: Date.now() + i, level: 'info', kind: 'route', model: 'm', message: 'hidden ' + i })
  assert.equal(document._writes, 0, 'zero DOM writes while modal and catalog are hidden')
  assert.equal(probe.state.status.port, 18604)
  assert.equal(probe.state.logs.length, 13)

  // Resume: modal host/node, focused input, catalog container and search input stay identical.
  document.hidden = false
  document.dispatchEvent({ type: 'visibilitychange' })
  assert.strictEqual(document.getElementById('kg-modal-host'), modalHost, 'modal host stable across resume')
  assert.strictEqual(findByClass(modalHost, 'modal'), modal, 'modal node stable across resume')
  const nameAfter = findAll(modal, (el) => el.tagName === 'INPUT' && el.getAttribute('placeholder') === 'My Provider')[0]
  assert.strictEqual(nameAfter, nameInput, 'focused modal input node stable')
  assert.equal(nameInput.value, 'Case Keep Name', 'modal input value preserved')
  assert.equal(document.activeElement, nameInput, 'modal input focus preserved')
  const catAfter = probe.getCatalog()
  assert.ok(catAfter)
  assert.strictEqual(catAfter.el, catRoot, 'catalog container stable')
  assert.strictEqual(catAfter.input, search, 'catalog search input stable')
  assert.equal(search.value, 'openai', 'catalog query preserved')
  assert.equal(probe.state.catalogQuery, 'openai')
  assert.ok(cat.entries.some((e) => !e.node.hidden && e.node.textContent.indexOf('OpenAI') >= 0), 'catalog filter still applied')
})

test('catalog smart banner masks keys and credential URLs; prefill preserves original case', async () => {
  const { sandbox, document, root } = createFakeDom()
  const probe = sandbox.__kgProbe
  await waitFor(() => probe.state.upstreams.length === 4 && !probe.state.loading, 'mock data load')
  const addBtn = findAll(root, (el) => el.tagName === 'BUTTON' && hasClass(el, 'btn-primary') && el.parentNode && hasClass(el.parentNode, 'page-actions'))[0]
  click(addBtn)
  const cat = probe.getCatalog()
  assert.ok(cat)
  const catRoot = cat.el
  const input = cat.input

  // Search index remains case-insensitive for regular tile lookup.
  typeInput(input, 'DeepSeek')
  assert.ok(cat.entries.some((e) => !e.node.hidden && e.node.textContent.indexOf('DeepSeek') >= 0), 'upper-case query matches presets')

  // Fictional key sample: never echoed (not even lower-cased) in the hint; prefill keeps exact case.
  const fakeKey = 'sk-FictSampleKEYAbCdEf123456'
  typeInput(input, fakeKey)
  const banner = findByClass(catRoot, 'smart-banner')
  assert.equal(banner.hidden, false, 'smart key banner shown')
  const keyBannerText = banner.textContent
  assert.ok(!keyBannerText.includes(fakeKey), 'full key not echoed in banner')
  assert.ok(!keyBannerText.toLowerCase().includes(fakeKey.toLowerCase()), 'no lower-cased key variant in banner')
  assert.ok(keyBannerText.includes('sk-••••••••'), 'key hint is masked')
  const keyCreateBtn = findAll(banner, (el) => el.tagName === 'BUTTON' && hasClass(el, 'btn-primary'))[0]
  click(keyCreateBtn)
  let modal = findByClass(document.getElementById('kg-modal-host'), 'modal')
  assert.ok(modal, 'editor opened from key banner')
  const keyInput = findAll(modal, (el) => el.tagName === 'INPUT' && el.getAttribute('type') === 'password')[0]
  assert.ok(keyInput, 'API key input present')
  assert.equal(keyInput.value, fakeKey, 'key prefill preserves original case exactly')
  fire(modal.parentNode, 'click')
  assert.equal(document.getElementById('kg-modal-host'), null, 'modal closed')
  assert.strictEqual(probe.getCatalog().input, input, 'catalog search input kept')

  // Fictional credential-bearing URL: hint drops credentials, path, query and fragment; prefill keeps every byte/case.
  const fakeUrl = 'https://DemoUser:FictPassWord123@Api.Example.invalid/v1/CasePath/KeepCase?FictToken=KeepThisCase#FragCase'
  typeInput(input, fakeUrl)
  const urlBanner = findByClass(catRoot, 'smart-banner')
  assert.equal(urlBanner.hidden, false, 'smart URL banner shown')
  const sub = findByClass(urlBanner, 'sb-sub')
  assert.ok(sub, 'smart URL sub text present')
  assert.equal(sub.textContent, 'https://api.example.invalid/••••', 'hint shows only scheme/host with masked path')
  for (const secretPart of ['DemoUser', 'FictPassWord123', 'CasePath', 'KeepCase', 'FictToken', 'KeepThisCase', 'FragCase', '@']) {
    assert.ok(!urlBanner.textContent.includes(secretPart), 'hint must not repeat ' + secretPart)
  }
  const urlCreateBtn = findAll(urlBanner, (el) => el.tagName === 'BUTTON' && hasClass(el, 'btn-primary'))[0]
  click(urlCreateBtn)
  modal = findByClass(document.getElementById('kg-modal-host'), 'modal')
  assert.ok(modal, 'editor opened from URL banner')
  const urlInputs = findAll(modal, (el) => el.tagName === 'INPUT' && el.getAttribute('placeholder') === 'https://...')
  assert.equal(urlInputs.length, 4)
  assert.equal(urlInputs[0].value, fakeUrl, 'URL prefill preserves path/query case exactly')
  assert.equal(probe.state.catalogQuery, fakeUrl, 'catalog query keeps original case')
})

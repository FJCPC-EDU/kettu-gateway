// Navigation guard unit tests (ui/runtime/guard.js) in jsdom:
//   - window.__kgNavGuard / window.__kgNoop installed, Location methods
//     neutralised where the engine allows it;
//   - capture-phase clicks on a[href] are always prevented: http(s) links
//     open through bridge.openExternal, # anchors and other schemes only
//     preventDefault, links with their own onclick are not opened twice;
//   - buttons, summaries, labels and form controls are never intercepted.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { JSDOM } from 'jsdom'

const here = path.dirname(fileURLToPath(import.meta.url))
const repo = path.resolve(here, '../..')
const guardSrc = fs.readFileSync(path.join(repo, 'ui/runtime/guard.js'), 'utf8')

function makeWindow() {
  const dom = new JSDOM('<!doctype html><body></body>', { runScripts: 'outside-only', url: 'http://localhost/' })
  const w = dom.window
  const opened = []
  w.__kgBridge = {
    openExternal(url, mode) {
      opened.push([url, mode])
      return Promise.resolve({ opened: true })
    },
  }
  w.eval(guardSrc)
  return { dom, w, d: w.document, opened }
}

function click(d, w, el) {
  const ev = new w.MouseEvent('click', { bubbles: true, cancelable: true })
  el.dispatchEvent(ev)
  return ev
}

function anchor(d, href, text = 'link') {
  const a = d.createElement('a')
  a.setAttribute('href', href)
  a.textContent = text
  d.body.append(a)
  return a
}

test('guard installs window.__kgNoop and neutralises Location methods at runtime', () => {
  const { w, opened } = makeWindow()
  assert.equal(w.__kgNavGuard, true)
  assert.equal(typeof w.__kgNoop, 'function')
  assert.equal(w.__kgNoop(), undefined)
  assert.equal(w.__kgNoop('https://example.com/'), undefined)
  assert.deepEqual(opened, [])

  // jsdom allows overriding Location.prototype: the guard's runtime attempt
  // replaces the navigation methods with the no-op (browsers that keep them
  // unforgeable are covered by the build-time rewrite to __kgNoop).
  const proto = Object.getPrototypeOf(w.location)
  for (const name of ['reload', 'replace', 'assign']) {
    assert.equal(proto[name], w.__kgNoop, 'Location.prototype.' + name + ' should be the guard no-op')
  }
  // Defining on the prototype never throws for the page.
  assert.equal(proto.reload.call(w.location), undefined)
})

test('external a[href] click is prevented and opens through bridge.openExternal', () => {
  const { d, w, opened } = makeWindow()
  const a = anchor(d, 'https://example.com/docs')
  const ev = click(d, w, a)
  assert.equal(ev.defaultPrevented, true)
  assert.deepEqual(opened, [['https://example.com/docs', 'open']])

  // Uppercase scheme is still an external link.
  const b = anchor(d, 'HTTP://example.com/upper')
  const ev2 = click(d, w, b)
  assert.equal(ev2.defaultPrevented, true)
  assert.deepEqual(opened.at(-1), ['HTTP://example.com/upper', 'open'])
  assert.equal(opened.length, 2)
})

test('same-page # anchors and non-http links only preventDefault', () => {
  const { d, w, opened } = makeWindow()
  for (const href of ['#section-1', '/relative/path', '?view=groups', 'mailto:a@example.com', 'javascript:void 0', 'file:///etc/passwd']) {
    const a = anchor(d, href)
    const ev = click(d, w, a)
    assert.equal(ev.defaultPrevented, true, href + ' click must be prevented')
  }
  assert.deepEqual(opened, [], 'no non-http(s) link may open externally')
})

test('a link with its own onclick handler is prevented but not opened twice', () => {
  const { d, w, opened } = makeWindow()
  let own = 0
  const a = anchor(d, 'https://example.com/handled')
  a.onclick = () => {
    own++
  }
  const ev = click(d, w, a)
  assert.equal(ev.defaultPrevented, true)
  assert.equal(own, 1, 'upstream onclick handler still runs')
  assert.deepEqual(opened, [], 'guard must not call openExternal when the link opens itself')
})

test('buttons, summaries, labels, form controls and anchors without href are not intercepted', () => {
  const { d, w, opened } = makeWindow()
  for (const tag of ['button', 'summary', 'label', 'input', 'select', 'textarea']) {
    const el = d.createElement(tag)
    d.body.append(el)
    const ev = click(d, w, el)
    assert.equal(ev.defaultPrevented, false, tag + ' click must not be prevented')
  }
  // A control nested in an anchor is still left alone.
  const wrapped = anchor(d, 'https://example.com/inside-button')
  const btn = d.createElement('button')
  wrapped.append(btn)
  const evBtn = click(d, w, btn)
  assert.equal(evBtn.defaultPrevented, false, 'button inside anchor must not be intercepted')
  // An anchor without href is not a link target.
  const plain = d.createElement('a')
  plain.textContent = 'plain'
  d.body.append(plain)
  const evPlain = click(d, w, plain)
  assert.equal(evPlain.defaultPrevented, false)
  assert.deepEqual(opened, [])
})

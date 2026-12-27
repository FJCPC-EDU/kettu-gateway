/* Inserted at the top of the Magpie app scope (inside __kgApp). The classic
 * scripts share this scope; adapt their UI hooks before they bind listeners.
 * No changes to the settings sent back to the gateway. */
const __kgApplyPrefs = applyPrefs
applyPrefs = function (settings, rate) {
  const changed = __kgApplyPrefs({
    ...settings,
    lang: window.__kgLocale || window.bootPrefs.lang || settings?.lang,
    theme: window.__kgThemeMode || settings?.theme,
    noBird: true,
    wallpaperOff: true,
    accent: '',
    contrast: '',
  }, rate)
  __kgTitle(settings)
  return changed
}

function __kgTitle(settings) {
  const name = settings?.name || settings?.nameEnv
  const title = (name ? name + ' · ' : '') + t('Kettu Gateway')
  if (document.title !== title) document.title = title
  const nav = $('#nav'), label = t('Main navigation')
  if (nav.getAttribute('aria-label') !== label) nav.setAttribute('aria-label', label)
}

// The two embedded sections have dynamic rows, not just data-t labels.
// Refresh each in sight after a language change, never under a live edit or
// by redrawing the (removed) Settings page and all its unrelated controls.
const __kgStaleSettings = new Set()
function __kgLocalizeSettings(id) {
  if (!__kgStaleSettings.has(id) || !prefs || document.hidden) return
  if (document.activeElement?.closest('.kg-embed') && document.activeElement.matches('input, textarea')) return
  __kgStaleSettings.delete(id)
  if (id === 'masking') {
    renderRedact(prefs, prefsKeep(prefs))
  } else {
    renderPort(prefs)
    renderBareIds(prefs)
    renderLAN(prefs)
    renderAllow(prefs)
    renderMTLS(prefs)
    renderHTTPS(prefs, true)
    renderCORS(prefs)
    window.instanceName?.(prefs, prefsKeep(prefs))
    if (providers) renderGatewayView()
  }
}

// The panel has one navigation tree. Its page tabs stay in the content, not
// mirrored into the tree. This also avoids observing entire pages for tabs.
// No window title-bar packing, flying selection or page transition in Kettu.
fitTop = navTopGo = window.__kgNoop
navMorph = (change) => change()
// Prefer the upstream reduced-motion rendering path: no flying birds,
// per-frame list movement, animated counters or modal morphs in a panel.
calm = () => true
const __kgSideGateway = renderSideGw
renderSideGw = function (gateway) {
  __kgSideGateway(gateway)
  const status = $('#sideGw')
  if (!status || status.hidden) return
  const state = t(sideGwAt.running ? 'Running' : 'Stopped')
  if (status.dataset.state !== state) status.dataset.state = state
  const label = state + ' · ' + status.title
  if (status.getAttribute('aria-label') !== label) status.setAttribute('aria-label', label)
}
const __kgSlide = slide
slide = (box, key) => { if (key !== 'nav') __kgSlide(box, key) }
const __kgTabs = matchMedia('(min-width: 704px)')
const __kgMarkNav = markNav
markNav = function (v) {
  const tab = tabOf(v)
  // A closed menu keeps the upstream parent selection. The open menu and
  // both visible layouts have a dedicated button for Routing groups.
  if (tab !== 'groups' || (!__kgTabs.matches && $('#kgPages').getAttribute('aria-expanded') !== 'true')) return __kgMarkNav(v)
  for (const b of $('#nav').querySelectorAll('button[data-view]')) {
    const active = b.dataset.view === tab
    b.classList.toggle('on', active)
    if (active) b.setAttribute('aria-current', 'page')
    else b.removeAttribute('aria-current')
  }
}
layoutNav = function () {
  const rail = sideQuery.matches && navPick !== 'top'
  const compact = !__kgTabs.matches
  const side = $('#side'), toggle = $('#sideToggle'), menu = $('#kgPages')
  if (!layoutNav.done) {
    NAV_SUBS = {}
    $('.side-scroll').append($('#nav'))
    $('.actions').prepend($('#sideGw'))
    side.hidden = false
    side.addEventListener('beforetoggle', (event) => {
      menu.setAttribute('aria-expanded', String(event.newState === 'open'))
      markNav(view)
    })
    side.addEventListener('click', (event) => {
      if (side.hasAttribute('popover') && event.target.closest('button[data-view]')) side.hidePopover()
    })
    __kgTabs.addEventListener('change', layoutNav)
    layoutNav.done = true
  } else if (rail === sideNav() && compact === side.hasAttribute('popover')) return

  document.body.classList.toggle('side-nav', rail)
  if (compact) side.setAttribute('popover', 'auto')
  else if (side.hasAttribute('popover')) {
    side.hidePopover()
    side.removeAttribute('popover')
  }
  if (rail) $('.side-top').append($('.brand'), toggle)
  else $('.top').prepend(toggle, $('.brand'))
  menu.hidden = !compact
  markNav(view)
  sideWidth()
  renderSideToggle()
  renderSideGw()
}

function __kgSetIcon(img, file) {
  var B = window.__kgBridge
  var key = String(file || '')
  if (!img) return
  try {
    img.src = B.iconUrlSync(key)
  } catch (e) {
    /* ignore */
  }
  B.iconUrl(key).then(
    function (url) {
      if (url && img.src !== url) img.src = url
    },
    function () {
      /* the monogram placeholder stays */
    },
  )
}

function __kgMaskSpan(file, failed) {
  var B = window.__kgBridge
  var key = String(file || '')
  var span = document.createElement('span')
  span.className = 'mask'
  function paint(url) {
    try {
      span.style.setProperty('--i', 'url("' + url + '")')
    } catch (e) {
      /* ignore */
    }
  }
  paint(B.iconMaskSync ? B.iconMaskSync(key) : B.iconUrlSync(key))
  B.iconUrl(key, true).then(
    function (url) {
      if (!url) {
        if (failed) {
          try { failed() } catch (e) {}
        }
        return
      }
      if (typeof Image === 'function') {
        try {
          var probe = new Image()
          probe.onload = function () { paint(url) }
          probe.onerror = function () {
            if (failed) {
              try { failed() } catch (e) {}
            }
          }
          probe.src = url
          return
        } catch (e) {
          /* fall through to paint */
        }
      }
      paint(url)
    },
    function () {
      if (failed) {
        try { failed() } catch (e) {}
      }
    },
  )
  return span
}

// Static labels join translateStatic; never apply it to user-provided names.
function __kgLabel(key, tag = 'span', cls = '') {
  const label = el(tag, cls, t(key))
  label.dataset.t = ''
  label.dataset.en = key
  return label
}
const __kgMaskFlow = maskFlow
maskFlow = function (sum, move) {
  const flow = __kgMaskFlow(sum, move)
  flow.querySelector('.msk-hub').title = t('Kettu Gateway')
  // Let the lines reach the row centres as the labels grow with --ui-scale.
  flow.querySelector('.mo-mid > svg').setAttribute('preserveAspectRatio', 'none')
  return flow
}

// Keep the exact publisher and npm spec available beside the license, not
// as a second product name in the sheet's heading. Never change the target.
function __kgPluginSource(listing, by, main) {
  if (!listing.package.startsWith('@magpie-community/')) return
  const source = el('details', 'kg-source')
  source.append(el('summary', '', t('Publisher and package')), el('code', '', by.textContent))
  main.append(source)
  by.replaceChildren(el('span', '', t('Community package') + ' · ' + listing.package.split('/')[1]))
}

// No external movie or poster in a custom view. Keep the demo's original
// eight steps, timing, pause and seek, updating only at step boundaries.
maskDemoBuild = function (body) {
  const root = el('div', 'kg-demo')
  const name = el('strong'), description = el('p'), position = el('span')
  const play = el('button', 'text action')
  const progress = el('input')
  progress.type = 'range'
  progress.min = 0
  progress.max = XQD_STEPS.length - 1
  root.append(name, description, play, progress, position)
  body.replaceChildren(root)
  let index = 0, playing = !matchMedia('(prefers-reduced-motion: reduce)').matches, seen = false, timer
  function wake() {
    clearTimeout(timer)
    if (!root.isConnected) {
      sight.disconnect()
      document.removeEventListener('visibilitychange', wake)
      return
    }
    if (body.hidden || document.hidden || $('#view-masking').hidden || $('#maskDemo').hidden) return
    // Initial text and manual seeking don't depend on an observer tick.
    const [at, heading, text] = XQD_STEPS[index]
    name.textContent = t(heading)
    description.textContent = t(text)
    play.textContent = t(playing ? 'Pause the demo' : 'Play the demo')
    progress.setAttribute('aria-label', t('Where the demo is'))
    progress.value = index
    position.textContent = (index + 1) + ' / ' + XQD_STEPS.length
    if (!playing || !seen) return
    const next = XQD_STEPS[index + 1]
    timer = setTimeout(() => {
      if (next) index++
      else playing = false
      wake()
    }, ((next?.[0] ?? XQD_END) - at) * 1000)
  }
  const sight = new IntersectionObserver((entries) => {
    seen = entries[entries.length - 1].isIntersecting
    if (seen || !root.isConnected) wake()
    else clearTimeout(timer)
  })
  sight.observe(root)
  document.addEventListener('visibilitychange', wake)
  play.onclick = () => {
    playing = !playing
    if (playing && index === XQD_STEPS.length - 1) index = 0
    wake()
  }
  progress.oninput = () => { playing = false; index = +progress.value; wake() }
  return { root, wake }
}

/* View routing for the seven Kettu pages: removed pages never become visible. */
function __kgRedirectView(v) {
  if (v === 'settings') return 'gateway'
  if (v === 'agents' || v === 'sessions' || v === 'library' || v === 'artifacts') return 'providers'
  return v
}

/* ------------------------------------------------------------------ Tier 3
 * Native host capabilities (0.3.0). The Go bridge (kettugw) answers these
 * RPCs through Tier 2; a build or computer without them answers -32601 and
 * the console keeps its previous behaviour (typed paths, gateway downloads).
 * The page never opens system dialogs on its own: every picker and save
 * dialog is the answer to a click of the user, who can always cancel it.
 */

// Native folder picker: {ok, dir} | {ok:true, canceled} | {ok:false, unsupported}.
function __kgNativeFolder(defaultPath) {
  const B = window.__kgBridge
  if (!B || !B.nativeFolder) return Promise.resolve({ ok: false, unsupported: true })
  return B.nativeFolder(defaultPath || '').then((dir) => {
    if (dir === null || dir === undefined) return { ok: false, unsupported: true }
    return { ok: true, dir: dir || '', canceled: !dir }
  })
}

// Native "Save as" dialog only: answers the chosen path, '' when cancelled,
// or null when no native dialog is available (fall back to the gateway
// route). The user can always cancel; nothing is written before a pick.
function __kgNativeSavePath(defaultName, title, defaultDir) {
  const B = window.__kgBridge
  if (!B || !B.nativeSavePath) return Promise.resolve(null)
  return B.nativeSavePath(defaultName || 'kettu-gateway', title || 'Save file', defaultDir || '').then(
    (path) => (typeof path === 'string' ? path : null),
    () => null,
  )
}

// Native "Save as" then write: the user picks the path in the system dialog
// and can cancel it there; the file is written only to that path. Falls back
// to {ok:false, unsupported:true} when the bridge has no dialog.
function __kgNativeSaveAs(defaultName, title, data, defaultDir) {
  return __kgNativeSavePath(defaultName, title, defaultDir).then((path) => {
    if (path === null) return { ok: false, unsupported: true }
    if (!path) return { ok: false, canceled: true }
    return __kgNativeSaveFile(path, data, true).then(
      (r) => ({ ok: true, path: (r && r.path) || path, bytes: r && r.bytes }),
      (e) => ({ ok: false, error: e }),
    )
  })
}

// Writes text or {base64} to the chosen path (the user picked it in a native
// dialog); overwrite:true replaces a same-named file the dialog already
// confirmed. Rejects with the bridge's error (-32001 conflict, -32002
// missing folder, ...).
function __kgNativeSaveFile(path, data, overwrite) {
  const B = window.__kgBridge
  if (!B || !B.nativeSaveFile) return Promise.reject(new Error('native save unavailable'))
  return B.nativeSaveFile(path, data, !!overwrite)
}

// Raw bytes of a gateway file response for native export: {base64} | null.
function __kgNativeReadArchive(q) {
  const B = window.__kgBridge
  if (!B || !B.nativeFileBase64) return Promise.resolve(null)
  return B.nativeFileBase64('/api/archive/file', q).catch(() => null)
}

// The gateway's usage CSV text (GET /api/usage/requests.csv) for the native
// save path: the same rows Export CSV shows, exactly as the gateway sends them.
function __kgNativeReadCsv(q) {
  const B = window.__kgBridge
  if (!B || !B.nativeReadCsv) return Promise.resolve(null)
  return B.nativeReadCsv(q).catch(() => null)
}

// Native "Open file" for a text file (masking word list import, transfer of a
// list written by Export): asks the open dialog and reads the file's text
// through the bridge. Answers:
//   {name, text, tooBig?}  a file the user chose
//   ''                     the user cancelled
//   null                   the native dialog is unavailable (caller falls
//                          back to the page's <input type=file>)
function __kgNativeOpenText(maxBytes) {
  const B = window.__kgBridge
  if (!B || !B.nativeOpenFile || !B.nativeReadFile) return Promise.resolve(null)
  return B.nativeOpenFile('Choose a file', '').then(
    (path) => {
      if (path === null || path === undefined) return null
      if (!path) return ''
      const name = String(path).split(/[\\/]/).pop() || 'file'
      return B.nativeReadFile(path, 'text').then(
        (r) => {
          if (!r || typeof r.text !== 'string') return ''
          if (typeof maxBytes === 'number' && maxBytes > 0 && r.bytes > maxBytes) return { name: name, text: '', tooBig: true }
          return { name: name, text: r.text }
        },
        () => '',
      )
    },
    () => null,
  )
}
// Save into the folder the user picked (or the default folder when empty).
function __kgNativeSaveTo(folder, name, data, overwrite) {
  const B = window.__kgBridge
  if (!B || !B.nativeSaveFile) return Promise.resolve({ ok: false, unsupported: true })
  const path = folder ? String(folder).replace(/[\\/]+$/, '') + (String(folder).includes('\\') ? '\\' : '/') + name : ''
  return B.nativeSaveFile(path, data, !!overwrite).then(
    (r) => ({ ok: true, path: (r && r.path) || path, bytes: r && r.bytes, overwritten: !!(r && r.overwritten) }),
    (e) => ({ ok: false, error: e }),
  )
}

// A small notice in the console's own status line (not window.alert).
function __kgNotify(text, tone) {
  try {
    if (typeof status === 'function') status(String(text), tone || 'ok')
  } catch (e) { /* best effort */ }
}

// File-picker fallback for non-native hosts: a plain <input type=file> that
// the user clicks (the sandboxed page may or may not open it).
function __kgPickFileDialog(accept, multiple) {
  return new Promise((resolve) => {
    const input = document.createElement('input')
    input.type = 'file'
    if (accept) input.accept = accept
    input.multiple = !!multiple
    input.hidden = true
    let done = false
    const finish = (files) => {
      if (done) return
      done = true
      input.remove()
      resolve(files || [])
    }
    input.onchange = () => finish([...(input.files || [])])
    // focus returns to the page when the dialog closes without a pick
    input.oncancel = () => finish([])
    document.body.appendChild(input)
    try {
      input.click()
    } catch (e) {
      finish([])
    }
  })
}

// Reads the user's chosen files (or, with the native dialog, one file the Go
// bridge opened for reading): [{ name, data: Uint8Array }].
function __kgNativeOpenFiles(opts) {
  const o = opts || {}
  const B = window.__kgBridge
  if (B && B.nativeOpenFile && B.nativeReadFile && !o.multiple) {
    return B.nativeOpenFile(o.title || 'Open file', o.defaultDir || '').then(
      (path) => {
        if (!path) return []
        return B.nativeReadFile(path, o.as || 'base64').then((r) => {
          const bytes = r && typeof r.base64 === 'string' ? __kgBase64Bytes(r.base64) : __kgUtf8Encode(String((r && r.text) || ''))
          const name = String(path).split(/[\\/]/).pop() || 'file'
          return [{ name: name, data: bytes }]
        })
      },
      () => [],
    )
  }
  return __kgPickFileDialog(o.accept || '', !!o.multiple).then(async (files) => {
    const out = []
    for (const f of files) {
      try {
        out.push({ name: f.name || 'file', data: new Uint8Array(await f.arrayBuffer()) })
      } catch (e) { /* skip unreadable */ }
    }
    return out
  })
}

function __kgBase64Bytes(b64) {
  const bin = atob(String(b64 || '').replace(/\s+/g, ''))
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}
function __kgUtf8Encode(text) {
  return new TextEncoder().encode(String(text == null ? '' : text))
}
function __kgBytesToBase64(bytes) {
  let bin = ''
  for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000))
  return btoa(bin)
}

// Live LAN interfaces for the Gateway page: merged into the state snapshot
// (providers.gateway.lanURLs / settings.lanURLs) while LAN sharing is off,
// and kept beside the gateway's own values while it is on. Refreshed at most
// every 30 s, and only while the Gateway page is visible.
const __kgLanState = { data: null, at: 0, inflight: null }
function __kgRefreshLan(force) {
  const B = window.__kgBridge
  if (!B || !B.nativeLan) return Promise.resolve(null)
  const now = Date.now()
  if (!force && __kgLanState.data && now - __kgLanState.at < 30000) return Promise.resolve(__kgLanState.data)
  if (__kgLanState.inflight) return __kgLanState.inflight
  __kgLanState.inflight = B.nativeLan()
    .then((net) => {
      __kgLanState.data = net && typeof net === 'object' ? net : null
      __kgLanState.at = Date.now()
      __kgLanState.inflight = null
      return __kgLanState.data
    })
    .catch(() => {
      __kgLanState.inflight = null
      return __kgLanState.data
    })
  return __kgLanState.inflight
}

// Native LAN addresses as URL list (+ the interface each one is on).
function __kgLanUrlsOf(net, port) {
  const urls = []
  const notes = {}
  if (!net || !Array.isArray(net.addresses)) return { urls, notes }
  const p = port || net.gatewayPort || 18425
  for (const a of net.addresses) {
    if (!a || typeof a.address !== 'string' || !a.address) continue
    let host = a.address
    // IPv6 literals (if a build ever reports them) need brackets in a URL
    if (host.includes(':') && !host.startsWith('[')) host = '[' + host + ']'
    urls.push('http://' + host + ':' + p)
    notes['http://' + host + ':' + p] = a
  }
  return { urls, notes }
}

// Make the live LAN interfaces part of the providers/settings snapshots the
// upstream renderers read. While LAN sharing is off the gateway lists no LAN
// URLs (lanURLs is only filled then), so the Gateway page showed just this
// computer; with the native bridge's interface list the page shows the real
// local addresses too, each with its interface name and kind. Nothing is
// shared by this: the list only says where the gateway would be reachable if
// LAN sharing is turned on.
function __kgMergeLan(net) {
  if (!net || !Array.isArray(net.addresses)) return
  const port = (prefs && prefs.port) || (net && net.gatewayPort) || 18425
  const lan = __kgLanUrlsOf(net, port)
  __kgLanState.urls = lan.urls
  __kgLanState.notes = lan.notes
  __kgLanApply()
}

function __kgLanApply() {
  const urls = __kgLanState.urls
  if (!Array.isArray(urls)) return
  const gw = providers && providers.gateway
  if (gw) {
    const have = Array.isArray(gw.lanURLs) ? gw.lanURLs.slice() : []
    if (!gw.lan) {
      // not sharing: show where it could be reached so the Address row has
      // real addresses to pick from (the switch still says Off)
      gw.lanURLs = urls.slice()
    } else if (urls.length) {
      // sharing: keep the gateway's own list, adding any interface it left
      // out (a VPN's, a second NIC's) at the end
      for (const u of urls) if (!have.includes(u)) have.push(u)
      gw.lanURLs = have
    }
  }
  if (prefs) {
    const have = Array.isArray(prefs.lanURLs) ? prefs.lanURLs.slice() : []
    if (!prefs.lan) prefs.lanURLs = urls.slice()
    else if (urls.length) {
      for (const u of urls) if (!have.includes(u)) have.push(u)
      prefs.lanURLs = have
    }
  }
}

// ------------------------------------------------------------------ Gateway
// page's native network panel: every local interface's IPv4, with kind and
// the sharing state, shown once under the embedded LAN settings.
function __kgNativeNetworkRow() {
  const net = __kgLanState.data
  let row = document.getElementById('kgNativeLanRow')
  if (!net || !Array.isArray(net.addresses)) {
    // No native network data (old gateway / host without bridge.lan): leave
    // the embedded LAN list exactly as upstream drew it.
    if (row) row.remove()
    return null
  }
  if (!row) {
    row = document.createElement('div')
    row.id = 'kgNativeLanRow'
    row.className = 'row pref kg-native-lan-row'
    const host = document.querySelector('#lanList')
    if (!host) return null
    host.parentNode.insertBefore(row, host)
  }
  const who = document.createElement('div')
  who.className = 'who'
  const name = document.createElement('div')
  name.className = 'name'
  name.textContent = '本机局域网地址'
  const sub = document.createElement('div')
  sub.className = 'sub'
  sub.textContent = '主机名 ' + (net.hostname || '—') + '，网卡 ' + (net.interfaces || []).length + ' 个'
  who.append(name, sub)
  const val = document.createElement('div')
  val.className = 'val'
  if (!net.addresses.length) {
    const none = document.createElement('span')
    none.className = 'hint'
    none.textContent = '未找到可用的局域网 IPv4 地址'
    val.append(none)
  } else {
    for (const a of net.addresses) {
      const chip = document.createElement('span')
      chip.className = 'kg-lan-addr' + (a.kind === 'internet' ? ' is-public' : '')
      const addr = document.createElement('code')
      addr.textContent = a.address
      chip.append(addr)
      if (a.interface) {
        const iface = document.createElement('span')
        iface.className = 'kg-lan-iface'
        iface.textContent = a.interface
        chip.append(iface)
      }
      val.append(chip)
    }
  }
  row.replaceChildren(who, val)
  row.dataset.addresses = net.addresses.length
  return row
}

// Wrap the upstream LAN renderer: draw the native network row after it and
// re-draw the upstream LAN list with the merged live URLs (only when the
// native data arrived after the first draw, to avoid a loop).
let __kgLanWrapped = false
function __kgWrapRenderLan() {
  if (__kgLanWrapped) return
  __kgLanWrapped = true
  const inner = renderLAN
  renderLAN = function (s) {
    __kgLanApply()
    const out = inner(s)
    __kgNativeNetworkRow()
    return out
  }
}

// Kick off the native LAN refresh when the Gateway page draws; a fresh answer
// merges into providers/settings and redraws the LAN list once.
function __kgLanKick() {
  const B = window.__kgBridge
  if (!B || !B.nativeLan) return
  __kgRefreshLan(false).then((net) => {
    if (!net) return
    __kgMergeLan(net)
    __kgLanApply()
    if (typeof renderLAN === 'function' && prefs && !document.hidden) {
      try { renderLAN(prefs) } catch (e) { /* ignore */ }
    }
    if (providers) {
      try { if (typeof renderGatewayView === 'function' && view === 'gateway') renderGatewayView() } catch (e) { /* ignore */ }
    }
  })
}

/* ------------------------------------------------------------------ native
 * pickers & exports (0.3.0). The console is a sandboxed Kettu page: no
 * <input type=file>, no <a download>, no page clipboard. The native bridge
 * fills those gaps with the system dialogs and file writes, always for the
 * path the user picked in the dialog.
 */

// Plugin page "browse" button (.pm-browse): open the system folder picker,
// put the returned folder in the install field. Falls back to the typed
// field when the bridge has no native picker.
function __kgInstallNativePicker() {
  const B = window.__kgBridge
  const form = document.querySelector('#view-plugins .pm-manual')
  if (!form) return
  const spec = form.querySelector('.pm-minput')
  if (!spec) return
  // The upstream "browse" button is not rendered in the sandbox (no picker),
  // so add our own next to the field when the bridge supports it.
  if (!B || !B.nativeFolder) return
  if (form.querySelector('.kg-native-browse')) return
  const b = document.createElement('button')
  b.type = 'button'
  b.className = 'pm-browse kg-native-browse'
  b.title = '选择本机上的一个文件夹'
  b.setAttribute('aria-label', '选择本机上的一个文件夹')
  b.innerHTML = '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7.5A1.5 1.5 0 0 1 4.5 6h4.2l1.8 2h8.9A1.5 1.5 0 0 1 21 9.5v8A1.5 1.5 0 0 1 19.5 19h-15A1.5 1.5 0 0 1 3 17.5z"/></svg>'
  let busy = false
  b.onclick = async () => {
    if (busy) return
    busy = true
    b.disabled = true
    try {
      const r = await __kgNativeFolder(spec.value && spec.value.length ? '' : '')
      if (r && r.ok && r.dir) {
        spec.value = r.dir
        spec.dispatchEvent(new Event('input', { bubbles: true }))
        spec.focus()
      } else if (r && r.ok && !r.dir) {
        // cancelled: nothing changes
      } else if (r && r.error && typeof status === 'function') {
        status('无法打开文件夹选择器：' + (r.error.message || r.error), 'err')
      }
    } finally {
      busy = false
      b.disabled = false
    }
  }
  // Place it right before the Install button, inside the .pm-mrow row.
  const row = form.querySelector('.pm-mrow') || spec
  if (row && row.classList && row.classList.contains('pm-mrow')) row.append(b)
  else spec.after(b)
}

function __kgObserveInstallForm() {
  const v = document.querySelector('#view-plugins')
  if (!v) return
  let scheduled = false
  const schedule = () => {
    if (scheduled) return
    scheduled = true
    setTimeout(() => {
      scheduled = false
      __kgInstallNativePicker()
    }, 60)
  }
  try {
    new MutationObserver(schedule).observe(v, { childList: true, subtree: true })
  } catch (e) { /* ignore */ }
  schedule()
}

// Start the native UI hooks after the app boots.
function __kgNativeStart() {
  __kgWrapRenderLan()
  __kgObserveInstallForm()
  __kgLanKick()
  // re-read the LAN list whenever Kettu's Gateway page becomes visible again
  const v = document.querySelector('#view-gateway')
  if (v) {
    try {
      new MutationObserver(() => {
        if (!v.hidden && !document.hidden) __kgLanKick()
      }).observe(v, { attributes: true, attributeFilter: ['hidden'] })
    } catch (e) { /* ignore */ }
  }
}


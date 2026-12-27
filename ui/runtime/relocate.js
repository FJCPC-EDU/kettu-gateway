/* DOM relocation for the seven-page shell.
 *
 * Runs right after the upstream core scripts register their plugin pages
 * (so #view-gateway and #view-masking exist) and before magpie.start().
 * The upstream Magpie app expects its Settings view to exist; Kettu requires
 * settings to be embedded inside the pages they belong to instead of a
 * Settings page. We move the existing settings blocks (same ids, same
 * classes, same rows) into the Gateway and Masking pages and hide the rest of
 * the Settings view.
 *
 * Anchors are element ids, never label text: the app has already translated
 * its labels by the time this runs.
 */
(function () {
  'use strict'
  var W = window
  var D = W.document

  function q(sel) {
    return D.querySelector(sel)
  }
  // The script runs before uiState hydration. Never paint the upstream
  // application chrome, even when opening the bridge takes a while.
  function isChinese() {
    return /^zh/i.test(W.__kgLocale || W.kettu?.locale || D.documentElement.lang)
  }
  const loading = D.createElement('div')
  loading.className = 'kg-loading'
  loading.setAttribute('role', 'status')
  loading.textContent = isChinese() ? '正在连接网关…' : 'Connecting to the gateway…'
  D.body.appendChild(loading)
  W.bootPrefs.noBird = true
  if (W.kettu?.locale) W.bootPrefs.lang = isChinese() ? 'zh' : 'en'

  const title = q('#pageTitle')
  title.classList.remove('sr-only')
  const heading = D.createElement('div')
  heading.className = 'kg-heading'
  title.before(heading)
  const menu = D.createElement('button')
  menu.type = 'button'
  menu.id = 'kgPages'
  menu.setAttribute('popovertarget', 'side')
  menu.setAttribute('aria-expanded', 'false')
  menu.setAttribute('aria-controls', 'side')
  menu.setAttribute('aria-labelledby', 'pageTitle kgSwitch')
  const hint = D.createElement('span')
  hint.id = 'kgSwitch'
  hint.className = 'sr-only'
  hint.dataset.t = ''
  hint.textContent = 'Switch page'
  menu.append(hint)
  heading.append(title, menu)

  const credits = D.createElement('details')
  credits.className = 'kg-credit'
  const summary = D.createElement('summary')
  summary.dataset.t = ''
  summary.textContent = 'Open source'
  const link = D.createElement('button')
  link.type = 'button'
  link.textContent = 'yetone/magpie · MIT ↗'
  link.onclick = () => W.__kgBridge.openExternal('https://github.com/yetone/magpie/blob/4a359a7a6e7172ebfb11b539c80377bd4b443ba8/LICENSE', 'open')
  const upstream = D.createElement('span')
  upstream.className = 'kg-credit-line'
  upstream.textContent = '© 2026 yetone'
  const self = D.createElement('span')
  self.className = 'kg-credit-line'
  self.textContent = 'Kettu Gateway · MIT · © 2026 FJCPC-EDU and contributors'
  credits.append(summary, link, upstream, self)
  q('.side-foot').append(credits)

  function makeSection(id, title) {
    var sec = D.createElement('section')
    sec.className = 'kg-embed'
    sec.id = id
    var head = D.createElement('div')
    head.className = 'row-head kg-embed-head'
    var label = D.createElement('span')
    label.className = 'label'
    label.setAttribute('data-t', title)
    label.textContent = title
    head.appendChild(label)
    sec.appendChild(head)
    return sec
  }

  // Move `kids[start..end)` of a container into a new section, in order.
  function sliceRange(page, startNode, endNode, includeAfter) {
    if (!page || !startNode || startNode.parentNode !== page) return null
    var kids = Array.prototype.slice.call(page.children)
    var start = kids.indexOf(startNode)
    if (start < 0) return null
    var end = endNode && endNode.parentNode === page ? kids.indexOf(endNode) : kids.length
    if (end < start) end = kids.length
    var moved = kids.slice(start, end)
    for (var i = 0; i < moved.length; i++) page.removeChild(moved[i])
    if (includeAfter && includeAfter.parentNode === page) moved.push(includeAfter)
    return moved
  }

  function relocateGatewaySettings() {
    var page = q('#setPage-network')
    var host = q('#view-gateway')
    if (!page || !host) return
    var start = q('#portList')
    var end = q('#webPageHead')
    var moved = sliceRange(page, start && start.previousElementSibling, end, q('#netMore'))
    if (!moved || !moved.length) return
    var sec = makeSection('kgGatewaySettings', 'Gateway settings')
    var sync = D.createElement('div')
    sync.id = 'kgRegistration'
    sync.innerHTML = '<label for="kgProtocol" data-t="Kettu provider">Kettu provider</label>' +
      '<select id="kgProtocol"><option value="anthropic">Anthropic</option><option value="chat">OpenAI Chat</option>' +
      '<option value="responses">OpenAI Responses</option><option value="gemini">Gemini</option></select>' +
      '<button type="button" class="btn" id="kgSyncProvider" data-t="Sync to Kettu">Sync to Kettu</button>'
    sec.appendChild(sync)
    for (var i = 0; i < moved.length; i++) sec.appendChild(moved[i])
    var anchor = q('#gwOwn') || q('#gwOwnHead')
    if (anchor && anchor.parentNode === host) {
      if (anchor.nextSibling) host.insertBefore(sec, anchor.nextSibling)
      else host.appendChild(sec)
    } else {
      host.appendChild(sec)
    }
  }

  function relocateMaskSettings() {
    var page = q('#setPage-privacy')
    var host = q('#view-masking')
    if (!page || !host) return
    var start = q('#maskMasterList')
    // Include the subscription-account and sign-in-page rows too: the
    // Providers page links to both from its notices and sign-in sheet.
    var end = q('#sessionReadsList')?.previousElementSibling || q('#discoveryList')?.previousElementSibling
    var moved = sliceRange(page, start, end, q('#privacyMore'))
    if (!moved || !moved.length) return
    var sec = makeSection('kgMaskSettings', 'Masking settings')
    for (var i = 0; i < moved.length; i++) sec.appendChild(moved[i])
    var one = q('#maskOne')
    if (one && one.parentNode === host) host.insertBefore(sec, one.nextSibling)
    else host.appendChild(sec)
  }

  function hideRemovedViews() {
    // Excluded pages stay in the DOM only because upstream scripts bind to
    // their ids at load; they are never shown and not part of navigation.
    var body = D.body
    if (body) body.classList.add('kg-port')
    var ids = ['agents', 'settings', 'sessions', 'library', 'artifacts', 'gallery', 'skydive']
    for (var i = 0; i < ids.length; i++) {
      var el = q('#view-' + ids[i])
      if (el) el.setAttribute('hidden', '')
    }
  }

  // Fallback banner when boot fails before the app draws its own status line.
  W.__kgBootError = function (e) {
    try {
      var box = D.getElementById('kgBootError')
      if (!box) {
        box = D.createElement('div')
        box.id = 'kgBootError'
        box.className = 'kg-boot-error'
        box.setAttribute('role', 'alert')
        D.body.appendChild(box)
      }
      loading.remove()
      const title = D.createElement('strong')
      title.textContent = isChinese() ? '网关控制台未能启动' : 'Gateway console failed to start'
      const help = D.createElement('p')
      help.textContent = isChinese() ? '请检查网关状态，然后重新打开此面板。' : 'Check the gateway status, then reopen this panel.'
      box.replaceChildren(title, help, String((e && e.message) || e))
    } catch (_) {
      /* ignore */
    }
  }

  W.__kgRelocate = function () {
    relocateGatewaySettings()
    relocateMaskSettings()
    hideRemovedViews()
    loading.remove()
  }
})()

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
    var disc = q('#discoveryList')
    var moved = sliceRange(page, start, disc && disc.previousElementSibling, q('#privacyMore'))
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
      box.textContent = 'Kettu Gateway UI failed to start: ' + String((e && e.message) || e)
    } catch (_) {
      /* ignore */
    }
  }

  W.__kgRelocate = function () {
    relocateGatewaySettings()
    relocateMaskSettings()
    hideRemovedViews()
    // Translate the new section headings and anything that moved.
    try {
      if (typeof W.setLocale === 'function') W.setLocale(D.documentElement.lang || 'zh')
    } catch (_) {
      /* ignore */
    }
  }
})()

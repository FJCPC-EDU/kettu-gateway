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

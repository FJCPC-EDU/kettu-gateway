/* Replaces upstream start.js: everything is loaded, wire the pages up.
 * Runs after uiState hydration, DOM relocation and the upstream scripts.
 * The window opens on ?view=, else the kept magpie.lastView, else Providers.
 */
function __kgStart() {
  // The embedded settings and the plugin tab strips only exist after the
  // upstream scripts have run. Include them in the initial translation.
  setLocale(window.__kgLocale || window.bootPrefs.lang)
  __kgTitle(prefs)
  const resumeLocale = () => window.__kgAppEvents.locale(window.__kgLocale)
  window.__kgAppEvents.locale = function (lang) {
    if (locale === lang) return
    if (document.hidden) {
      document.addEventListener('visibilitychange', resumeLocale, { once: true })
      return
    }
    setLocale(lang)
    __kgTitle(prefs)
    renderSideToggle()
    renderSideGw()
    __kgStaleSettings.add('gateway').add('masking')
    __kgLocalizeSettings(view)
    // Identical data normally keeps the old chart. Redraw from memory in
    // the foreground, otherwise let the next open draw the new labels.
    if (view !== 'usage' || usageTab !== 'usage') usageFor = ''
    if (view === 'usage') {
      renderUsageTab()
      if (usageTab === 'usage' && usage) renderUsage()
      if (usageTab === 'sessions' && sessions && sessStats) renderSessions()
      if (usageTab === 'requests' && ledger) renderLedger()
      if (usageTab === 'context') window.renderContext?.()
    } else if (view === 'masking') {
      maskDrawAll()
      xqd?.wake()
    } else if (view === 'plugins') window.loadPlugins?.()
    else if (view === 'providers' && providers && editing === null && !importing && !importingApps) renderProviders(true)
    else magpie.call(view, 'relang')
  }
  __kgProviders()
  __kgUsage()
  magpie.start()
  navHides()
  var OPEN_VIEWS = ['providers', 'plugins', ...magpie.pages()]
  var asked = params.get('view') || ''
  var kept = ''
  try {
    kept = localStorage.getItem('magpie.lastView') || ''
  } catch (e) {
    /* none kept */
  }
  var first = OPEN_VIEWS.indexOf(asked) >= 0 ? asked : OPEN_VIEWS.indexOf(kept) >= 0 ? kept : 'providers'
  // settings no longer has a page of its own; the embedded blocks live on
  // Gateway and Masking.
  if (first === 'settings') first = 'gateway'
  if (first === 'agents') first = 'providers'
  if (mode === 'window' && !sideNav()) slide($('#nav'), 'nav')
  show(first)
  load()
  // Settings feed the embedded blocks (port, LAN, CORS, allow list, masking),
  // so read them once in the background even before a page asks for them.
  if (typeof loadSettings === 'function') {
    loadSettings().catch(function () {})
  }
  // Tier 3 native hooks: real LAN addresses on the Gateway page, native
  // folder picker on the Plugins page, native export/import helpers.
  try {
    __kgNativeStart()
  } catch (e) {
    window.console && console.warn('[kettu-gateway] native hooks', e)
  }
}

// Keep the original inputs, rows, add-sheet handlers and editor. The
// catalog is inline on first use, then a dialog over the list. It must not
// be a top-layer <dialog>: the editor and account menus open above it.
function __kgProviders() {
  const page = $('#view-providers'), list = $('#providers'), sheet = $('#addSheet')
  const columns = el('div', 'kg-pv-columns')
  const count = el('span', 'kg-count')
  columns.append(__kgLabel('Available providers'), count, el('span', 'grow'), __kgLabel('Account or key'))
  columns.hidden = true
  const loading = __kgLabel('Loading providers…', 'span', 'kg-pv-loading')
  loading.setAttribute('role', 'status')
  list.before(loading, columns)
  const curtain = el('div', 'kg-chooser')
  sheet.before(curtain)
  curtain.append(sheet)
  const backdrop = backdropClick(curtain, (e) => e.target === curtain)
  curtain.onclick = (e) => {
    if (backdrop(e) && !page.classList.contains('pv-empty') && $('#modal').hidden) closeAddSheet()
  }

  // Only these two persistent hosts can hide/show an already open picker.
  // The editor owns the background while it is up; never undo its inert.
  const held = new Set()
  function background() {
    if (!$('#modal').hidden) return
    const open = !page.hidden && !sheet.hidden && !page.classList.contains('pv-empty')
    if (open === !!held.size) return
    if (open) {
      for (const node of [$('#side'), $('.top'), ...page.children]) {
        if (node === curtain || node.inert) continue
        node.inert = true
        held.add(node)
      }
    } else {
      for (const node of held) node.inert = false
      held.clear()
    }
  }
  const visibility = new MutationObserver(background)
  for (const node of [page, $('#modal')]) visibility.observe(node, { attributeFilter: ['hidden'] })

  const draw = renderAdd
  renderAdd = function () {
    const editor = draw()
    const n = String(list.childElementCount)
    if (count.textContent !== n) count.textContent = n
    columns.hidden = !list.childElementCount || !!providers.providerGroups?.length || !!pvSel
    if (!sheet.hidden) {
      const back = $('#pvBack'), head = sheet.querySelector('.row-head')
      const title = el('div', 'kg-choice-title')
      const name = el('h2', '', t(back ? 'Add a provider' : 'Add your first provider'))
      name.id = 'kgChoiceTitle'
      title.append(name)
      if (back) {
        sheet.setAttribute('role', 'dialog')
        sheet.setAttribute('aria-modal', 'true')
        sheet.setAttribute('aria-labelledby', name.id)
        back.replaceChildren(svg(CROSS, 16, 1.6))
        title.append(back)
      } else {
        sheet.removeAttribute('role')
        sheet.removeAttribute('aria-modal')
        sheet.removeAttribute('aria-labelledby')
        head.querySelector('.label')?.remove()
        title.append(el('p', '', t('No providers yet. Choose a service below or use a custom URL.')))
      }
      sheet.prepend(title)
      head.querySelector('.find').setAttribute('aria-label', t('Find a provider'))
    }
    background()
    return editor
  }

  // Surface the existing right-click menu for touch and keyboard users.
  // Assemble with the row, not by scanning the list after each refresh.
  const makeSwitch = providerSwitch
  providerSwitch = function (provider) {
    const controls = document.createDocumentFragment()
    const more = el('button', 'icon kg-more')
    more.type = 'button'
    more.title = t('Manage provider')
    more.setAttribute('aria-label', more.title)
    more.setAttribute('aria-haspopup', 'menu')
    more.append(svg(DOTS, 17, 2.3))
    more.onclick = (event) => {
      event.stopPropagation()
      pvg().then(() => { if (more.isConnected) window.pvMenu?.(more, provider) })
    }
    controls.append(makeSwitch(provider), more)
    return controls
  }

  // A failed first read is not an empty list and must not leave five
  // skeletons up permanently. Refresh the data, never the document.
  const read = loadProvidersNow
  loadProvidersNow = async function () {
    try {
      return await read()
    } catch (error) {
      if (!providers && !page.hidden && !document.hidden) {
        page.classList.remove('loading')
        page.removeAttribute('aria-busy')
        const box = el('div', 'kg-read-error')
        box.setAttribute('role', 'alert')
        const retry = el('button', 'text action', t('Retry'))
        retry.id = 'kgRetry'
        retry.onclick = () => {
          if ($('#status').title === tRefusal(error.message)) status('')
          loadProviders().catch(statusErr)
        }
        box.append(el('strong', '', t('Could not load providers')), retry)
        list.hidden = false
        list.replaceChildren(box)
      }
      throw error
    }
  }
}

// Same series, time buckets and cache toggle as the Usage overview. The
// exact values are also available without hover, only built when expanded.
function __kgUsage() {
  const chart = $('#chart')
  const details = el('details', 'kg-timeline')
  const summary = el('summary')
  const table = el('table')
  details.append(summary, table)
  function rows() {
    if (!details.open || !usage?.calls) return table.replaceChildren()
    const header = el('tr')
    for (const name of ['Time period', 'Input tokens', 'Output tokens']) header.append(el('th', '', t(name)))
    const body = el('tbody')
    const format = new Intl.NumberFormat(intlLang())
    for (const point of usage.series) {
      const row = el('tr')
      const when = usage.bucket === 'hour' ? point.label + ':00' : point.time ? new Date(point.time).toLocaleDateString(intlLang()) : point.label
      row.append(el('th', '', when), el('td', '', format.format(usageTokens(point) - point.output)), el('td', '', format.format(point.output)))
      body.append(row)
    }
    table.setAttribute('aria-label', t('Token counts by time'))
    table.replaceChildren(header, body)
  }
  details.ontoggle = rows
  const draw = renderUsage
  renderUsage = function () {
    draw()
    if (chart.hidden || document.hidden || $('#view-usage').hidden) return
    summary.replaceChildren(el('strong', '', t('Token activity')), el('span', 'kg-input', t('Input tokens')), el('span', 'kg-output', t('Output tokens')))
    summary.title = t('View details')
    chart.prepend(details)
    if (details.open) rows()
  }
}

__kgStart()

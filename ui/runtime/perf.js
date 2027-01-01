/* Injected inside __kgApp; do not change the host's clock or DOM APIs. */
const { setTimeout, clearTimeout, setInterval, clearInterval } = window.__kgBridge.timers

// Upstream has several always-running intervals that immediately return when
// their own page is hidden. Do not register them until the page is shown.
function __kgWhileShown(selector, fn, ms) {
  const node = $(selector)
  let id
  function sync() {
    if (node.hidden) { clearInterval(id); id = 0 }
    else id ||= setInterval(fn, ms)
  }
  new MutationObserver(sync).observe(node, { attributes: true, attributeFilter: ['hidden'] })
  sync()
}

// A traffic event means the ledger changed, not that the user requested a
// fresh quota check. Refresh only the active usage tab, at most twice/sec.
let __kgUsageTimer = 0
function __kgUsageChanged() {
  if (view !== 'usage' || __kgUsageTimer || __kgOpening) return
  __kgUsageTimer = setTimeout(() => {
    __kgUsageTimer = 0
    if (view === 'usage' && !loadBack.flight && !__kgOpening && usageDrawn()) refreshUsage()
  }, 500)
}

// Use the kept list only if the local bridge is actually slow. Sending both
// reads speculatively doubles large catalog transfers on a normal start.
async function __kgLastProviders(fresh) {
  let timer
  try {
    return await Promise.race([
      fresh.then(() => null, () => null),
      new Promise(resolve => {
        timer = setTimeout(() => resolve(api('providers?last=1').catch(() => null)), 300)
      }),
    ])
  } finally { clearTimeout(timer) }
}

// Cross a paint boundary first, then mount outside the animation callback:
// a synchronous layout inside rAF holds up the frame it was meant to show.
function __kgAfterPaint(run) {
  let task
  let frame = requestAnimationFrame(() => {
    frame = requestAnimationFrame(() => { task = setTimeout(run, 0) })
  })
  return () => { cancelAnimationFrame(frame); clearTimeout(task) }
}

// Paint the selected page before mounting its controls or starting an
// expensive re-read. Warm pages show their real content, never a skeleton.
// A second click supersedes a pending mount before it can start a poll.
const __kgOpened = new Set()
let __kgOpening
function __kgFirstPaint(id) {
  if (!['routing', 'groups', 'gateway', 'usage', 'masking'].includes(id)) return
  if (!load.done) { __kgOpened.add(id); return }
  const warm = __kgOpened.has(id)
  if (warm && rtView(id)) return // routing resumes via its own visibility observer
  let progress
  if (!warm) {
    progress = el('div', 'skeleton sk-line')
    progress.setAttribute('role', 'progressbar')
    progress.setAttribute('aria-label', t(pageName(id)))
    $('#view-' + id).prepend(progress)
  }
  return new Promise(resolve => {
    const cancel = __kgAfterPaint(() => finish(true))
    function finish(active) {
      if (__kgOpening !== finish) return
      __kgOpening = null
      cancel()
      progress?.remove()
      if (active) __kgOpened.add(id)
      resolve(active)
    }
    __kgOpening = finish
  })
}

// Settings itself is not a page in Kettu. Only render the relocated block in
// sight. Remember which blocks have been drawn until settings/locale change.
const __kgDrawn = new Map()
function __kgEmbed() {
  if (document.hidden || !prefs || __kgDrawn.get(view) === locale) return
  const s = prefs
  if (view === 'gateway') {
    renderPort(s)
    renderBareIds(s)
    renderLAN(s)
    renderAllow(s)
    renderMTLS(s)
    renderHTTPS(s)
    renderCORS(s)
    __kgDep('instancename.js')
    instanceName(s, prefsBase)
  } else if (view === 'masking') {
    renderRedact(s, prefsBase)
    __kgDep('skillcheckpref.js')
    renderSkillCheck(s, prefsBase)
    __kgDep('accountdiscovery.js')
    if (typeof window.renderDiscovery === 'function') window.renderDiscovery(s, prefsBase)
  } else return
  __kgDrawn.set(view, locale)
}

// Coalesce input and compositionend + input into a single commit. Keep the
// original control attached, including when the Add toolbar floats on scroll.
function __kgSearch(input, draw) {
  let frame = 0, composing = false, last
  function schedule(e) {
    if (composing || e?.isComposing) return
    last = e
    if (frame) return
    frame = requestAnimationFrame(() => window.__kgBridge.whenVisible(() => {
      frame = 0
      if (!composing && input.isConnected) draw(last)
      last = null
    }))
  }
  input.addEventListener('compositionstart', () => { composing = true })
  input.addEventListener('compositionend', e => { composing = false; schedule(e) })
  input.oninput = schedule
  return () => composing || !!frame
}

// One index per Add sheet (never retain a previous providers response). The
// short sections and signing controls keep their original DOM.
function __kgCatalog(root) {
  const view = $('#view-providers')
  // A first provider is inline; later additions scroll inside the dialog.
  const page = $('#pvBack') ? $('#addSheet') : view
  const groups = [
    ['vendor', '官方直连 / Official'],
    ['relay', '聚合平台 / Aggregators'],
    ['local', '本地模型 / Local'],
    ['free', '免费额度 / Free tier'],
    // Remote Magpie connects to another installation, outside the API groups.
    ['remote', "Another computer's magpie", 'shared on its network'],
  ]
  // presets.go marks keyless relays. OpenRouter and ClinePass also list
  // free models with a key (balance.go and cline.go).
  const freeWithKey = new Set(['openrouter', 'clinepass'])
  const windowAbove = 96
  const ids = new Map()
  for (const p of providers.presets) {
    if (p.kind !== 'partner' && !p.sponsored) ids.set(p.id, p)
  }
  const sections = new Map()
  const byKind = new Map()
  for (const p of ids.values()) {
    if (p.id.endsWith('-cn') && ids.has(p.id.slice(0, -3))) continue
    const kind = p.kind === 'relay' && (p.noKey || freeWithKey.has(p.id)) ? 'free' : p.kind
    if (!byKind.has(kind)) byKind.set(kind, [])
    byKind.get(kind).push({ p, cn: ids.get(p.id + '-cn') })
  }
  const protocols = ['chat', 'responses', 'anthropic']
  let matched = 0, syncFilters
  const words = new WeakMap()
  function keywords(p) {
    if (!words.has(p)) words.set(p, [p.name, p.id, ...protocols.map(key => p[key] && hostOf(p[key])), p.note, p.note && t(p.note)].join('\n').toLowerCase())
    return words.get(p)
  }
  function section(kind, make, terms, required) {
    const all = byKind.get(kind)
    if (!all) return []
    const rows = terms.length || required.length ? all.filter(({ p, cn }) =>
      required.every(key => p[key] || cn?.[key]) &&
      terms.every(term => keywords(p).includes(term) || (cn && keywords(cn).includes(term)))) : all
    matched += rows.length
    let part = sections.get(kind)
    if (!rows.length) {
      sections.delete(kind)
      return []
    }
    if (!part) {
      const grid = make(), head = grid.previousElementSibling
      head.remove()
      grid.remove()
      part = { head, grid, nodes: new Map() }
      sections.set(kind, part)
    }
    if (!part.rows || rows.length !== part.rows.length || rows.some((row, i) => part.rows[i] !== row)) {
      part.rows = rows
      part.start = -1
    }
    return [part.head, part.grid]
  }

  // Fixed-height vendor tiles. Use the actual computed column count and tile
  // height; keep the full grid's geometry, but only mount the visible rows +
  // overscan. A focused tile and its Tab neighbours survive an offscreen jump.
  function layout(part, measure) {
    const { grid, rows, nodes } = part
    const make = ({ p, cn }) => cn ? pairTile(p, cn) : tile(p)
    const long = rows.length > windowAbove
    let start = 0, end = rows.length, cols = 1, tracks = '', above = '', below = ''
    if (long) {
      if (!grid.firstElementChild) {
        const node = make(rows[0])
        nodes.set(rows[0], node)
        grid.append(node)
      }
      if (measure || !part.metrics) {
        const style = getComputedStyle(grid)
        const h = grid.firstElementChild.offsetHeight || 34
        part.metrics = {
          cols: grid.clientWidth ? style.gridTemplateColumns.split(/\s+/).length : 3,
          offset: grid.getBoundingClientRect().top - page.getBoundingClientRect().top + page.scrollTop,
          height: page.clientHeight || innerHeight, stride: h + (parseFloat(style.rowGap) || 0), h,
        }
      }
      cols = part.metrics.cols
      const { stride, height, offset } = part.metrics
      const top = page.scrollTop - offset, count = Math.ceil(rows.length / cols)
      // Slide in small blocks, not at every row boundary. Padding replaces
      // offscreen tracks, so the grid never has to lay out the whole catalog.
      const step = Math.max(2, Math.ceil(height / stride / 6))
      start = Math.min(count - 1, Math.max(0, Math.floor(top / stride / step) - 1) * step) * cols
      end = Math.min(rows.length, Math.max(1, (Math.ceil((top + height) / stride / step) + 1) * step) * cols)
      above = start / cols * stride + 'px'
      below = (count - Math.ceil(end / cols)) * stride + 'px'
    }
    const focus = document.activeElement
    const at = grid.contains(focus) ? rows.findIndex(row => nodes.get(row) === focus) : -1
    if (at >= 0 && (at < start || at >= end)) {
      tracks = `repeat(${Math.ceil(rows.length / cols)}, ${part.metrics.h}px)`
      above = below = ''
    }
    if (start === part.start && end === part.end && tracks === part.tracks && cols === part.cols && above === part.above && below === part.below) return
    Object.assign(part, { start, end, tracks, cols, above, below })
    grid.style.gridTemplateRows = tracks
    grid.style.paddingTop = above
    grid.style.paddingBottom = below
    // Keep an ordered set of actual buttons in place on fast wheel scrolls.
    // Signed-in, paired and decorated choices are never recycled, nor is a
    // focused/pressed button: those follow their records below.
    const plain = ({ p, cn }) => !cn && !p.added
    if (long && !measure && !editing && at < 0 && !grid.matches(':active') && [...nodes.keys()].every(plain)) {
      const next = rows.slice(start, end)
      if (next.every(plain)) {
        const slots = nodes.values(), now = new Map()
        for (const row of next) {
          const slot = slots.next().value
          if (slot?.style.gridArea) slot.style.gridArea = ''
          const n = tile(row.p, slot)
          if (!slot) grid.append(n)
          now.set(row, n)
        }
        for (const n of slots) n.remove()
        part.nodes = now
        return
      }
    }
    const indices = []
    if (at >= 0 && at < start) for (let i = Math.max(0, at - 1); i < Math.min(start, at + 2); ++i) indices.push(i)
    for (let i = start; i < end; ++i) indices.push(i)
    if (at >= end) for (let i = Math.max(end, at - 1); i < Math.min(rows.length, at + 2); ++i) indices.push(i)

    // Reuse the upstream icon pool, but only from tiles leaving the window.
    const keep = new Map(indices.map(i => [rows[i], nodes.get(rows[i])]))
    const spare = []
    for (const [row, node] of nodes) if (!keep.has(row)) { node.remove(); spare.push(node) }
    const previous = keptIcons
    if (spare.length) keepIcons(...spare)
    try {
      for (const i of indices) {
        const row = rows[i]
        const n = keep.get(row) || make(row)
        const area = tracks ? `${Math.floor(i / cols) + 1} / ${i % cols + 1}` : ''
        if (n.style.gridArea !== area) n.style.gridArea = area
        keep.set(row, n)
      }
    } finally { keptIcons = previous }
    replaceKeeping(grid, [...keep.values()])
    part.nodes = keep
  }
  let frame = 0, cancelOpen, resized = false
  function update(measure) {
    if (!document.hidden && !view.hidden && !page.hidden && root.isConnected) {
      for (const part of sections.values()) layout(part, measure)
    }
  }
  function schedule() {
    if (!frame && !view.hidden && !page.hidden && !cancelOpen) frame = requestAnimationFrame(() => {
      frame = 0
      update(resized)
      resized = false
    })
  }
  const ro = new ResizeObserver(() => { resized = true; schedule() })
  ro.observe(page)
  ro.observe(root)
  page.addEventListener('scroll', schedule, { passive: true })
  return {
    controls(q) {
      const bar = el('div', 'kg-catalog-filters')
      bar.setAttribute('role', 'group')
      bar.setAttribute('aria-label', t('Filter API presets by protocol'))
      bar.title = t('Select multiple protocols to require all of them.')
      const buttons = new Map()
      const terms = () => q.value.trim().split(/\s+/).filter(Boolean)
      function search(value) {
        q.value = value
        q.dispatchEvent(new Event('input', { bubbles: true }))
      }
      for (const [key, label] of [['chat', 'OpenAI Chat'], ['responses', 'Responses'], ['anthropic', 'Anthropic']]) {
        const b = el('button', 'text action', label)
        b.type = 'button'
        b.dataset.protocol = key
        b.onclick = () => {
          const token = 'proto:' + key, parts = terms()
          search(parts.some(p => p.toLowerCase() === token)
            ? parts.filter(p => p.toLowerCase() !== token).join(' ')
            : [...parts, token].join(' '))
        }
        buttons.set(key, b)
        bar.append(b)
      }
      const count = el('span', 'muted')
      count.setAttribute('role', 'status')
      count.setAttribute('aria-live', 'polite')
      count.setAttribute('aria-atomic', 'true')
      const reset = el('button', 'text action', t('Reset filters'))
      reset.type = 'button'
      reset.onclick = () => { search(''); q.focus() }
      bar.append(count, reset)
      root.before(bar)
      syncFilters = () => {
        const active = new Set(terms().map(p => p.toLowerCase()))
        for (const [key, b] of buttons) {
          const pressed = active.has('proto:' + key)
          b.setAttribute('aria-pressed', String(pressed))
          b.classList.toggle('on', pressed)
        }
        count.textContent = t('API presets: {n}', { n: matched })
        reset.disabled = !q.value.trim()
      }
    },
    groups(make, f) {
      matched = 0
      const terms = f ? f.split(/\s+/) : []
      const required = terms.filter(term => term.startsWith('proto:')).map(term => term.slice(6))
      const text = terms.filter(term => !term.startsWith('proto:'))
      if (required.some(key => !protocols.includes(key))) return []
      return groups.flatMap(([kind, title, hint]) => {
        const label = title.toLowerCase()
        return section(kind, () => make(title, hint), text.filter(term => !label.includes(term)), required)
      })
    },
    update() {
      cancelOpen?.()
      cancelOpen = null
      update(true)
      syncFilters?.()
    },
    open(draw) {
      if (ids.size <= windowAbove) return draw()
      // The search field and actions are live before the first grid layout.
      // Typing earlier runs the filtered draw instead of the initial one.
      root.append(el('div', 'skeleton sk-line'))
      cancelOpen = __kgAfterPaint(() => {
        if (view.hidden || page.hidden) providersBehind = true
        else if (root.isConnected) draw()
      })
    },
    close() {
      page.removeEventListener('scroll', schedule)
      ro.disconnect()
      cancelOpen?.()
      cancelAnimationFrame(frame)
    },
  }
}

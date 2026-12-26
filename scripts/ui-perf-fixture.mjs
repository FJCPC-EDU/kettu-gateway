// Test transport shared by the offline browser probe and jsdom. Not a build input.
import { readFileSync } from 'node:fs'

export function fixture(presets = 0, listings = 0) {
  const data = JSON.parse(readFileSync(new URL('../ui/mock/golden.json', import.meta.url), 'utf8'))
  for (let i = 0; i < presets; ++i) {
    data.providers.presets.push({
      id: 'demo-' + i, kind: 'vendor', name: '中文模型供应商 ' + i,
      icon: 'demo-' + i % 12, chat: `https://vendor-${i}.invalid/v1`,
    })
  }
  for (let i = 0; i < listings; ++i) {
    data['plugins-listings'].listings.push({
      package: '@offline/provider-' + i, kind: 'provider', name: '中文模型插件 ' + i,
      summary: { zh: '离线目录', en: 'Offline catalog' }, providers: ['demo-' + i],
      npm: { weekly: i, version: '1.0.0' },
    })
  }
  return data
}

export function offlineHost(data = fixture(), traceDelay = 60, native = null) {
  const calls = []
  const requests = []
  const iconCalls = []
  const nativeCalls = []
  const empty = {
    sessions: { sessions: [] }, 'sessions/stats': { from: '', to: '', days: [], agents: {}, keys: [] },
    context: { days: 7, agents: [], sessions: [] }, tune: { days: 7, gateway: false, agents: [] },
    'plugins/search': { hits: [] }, 'usage/checkins/off': [],
  }
  const listeners = {}
  function answer(method, p) {
    if (method === 'uiState.get') return p.key ? { value: data.uiState[p.key] } : { values: data.uiState }
    if (method === 'uiState.set') {
      if (p.value == null) delete data.uiState[p.key]
      else data.uiState[p.key] = p.value
      return { saved: true }
    }
    if (method === 'migration') return { values: {} }
    if (method === 'icon') {
      iconCalls.push(p.name)
      return { url: 'data:image/svg+xml;base64,' + Buffer.from('<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24"><circle cx="12" cy="12" r="10"/></svg>').toString('base64') }
    }
    if (method === 'kettu.openExternal') return { opened: p.mode !== 'copy', copied: p.mode === 'copy' }
    // Tier 3 native host methods (0.3.0): with a native handler supplied the
    // call is answered by it (jsdom tests of the native UI); without one the
    // mock answers like an older gateway: -32601 method not found, so
    // callers fall back to their pre-0.3.0 behaviour.
    if (method.startsWith('kettu.')) {
      nativeCalls.push({ method, params: p })
      if (native && typeof native[method] === 'function') return native[method](p)
      throw Object.assign(new Error('Unexpected offline method: ' + method), { code: -32601 })
    }
    if (method !== 'http.request') throw new Error('Unexpected offline method: ' + method)
    const key = p.path.replace(/^\/api\//, '')
    const query = p.query || {}
    let result = data[key] ?? data[key.replaceAll('/', '-')] ?? empty[key] ?? {}
    if (key === 'usage') result = data['usage?period=' + (query.period || 'today')] || result
    if (key === 'gateway/trace') result = { ...result, now: Date.now() }
    if (key === 'usage/requests') {
      const offset = +query.offset || 0
      result = { ...result, offset, rows: result.rows.slice(offset, offset + (+query.limit || 50)) }
    }
    if (key === 'masking/records') {
      const rows = (result.records || result).filter(r => !query.before || +r.key < +query.before)
      const records = rows.slice(0, +query.limit || 40)
      result = { records, more: records.length < rows.length }
    }
    return { status: 200, headers: { 'content-type': 'application/json' }, body: JSON.stringify(result) }
  }
  const on = key => fn => { listeners[key] = fn; return () => { delete listeners[key] } }
  return {
    theme: { mode: 'dark', tokens: {} }, locale: 'zh-CN', view: 'console', params: {},
    calls, requests, iconCalls, nativeCalls, listeners, onMessage: on('message'), onTheme: on('theme'), onLocale: on('locale'),
    postMessage({ reqId, type, method, params = {} }) {
      calls.push(params.path || method)
      requests.push({ rpc: method, http: params.method || null, path: params.path || null, body: params.body ?? null })
      const ms = params.path === '/api/gateway/trace' && params.query?.wait === '1' ? traceDelay : 0
      setTimeout(() => {
        try {
          const result = answer(method, params)
          listeners.message({ reqId, type: type + '.result', ok: true, result })
        } catch (e) {
          listeners.message({ reqId, type: type + '.result', ok: false, error: { code: typeof e.code === 'number' ? e.code : -32000, message: e.message || String(e) } })
        }
      }, ms)
    },
  }
}

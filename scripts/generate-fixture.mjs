// Deterministic offline scenarios for the seven-page DOM and browser tests.
// No inputs: never read settings, request recordings, the environment or a gateway.
import { writeFileSync } from 'node:fs'

const url = 'http://127.0.0.1:18425'
const builtins = ['gateway', 'routing', 'usage', 'masking'].map(page => ({
  id: page === 'masking' ? 'redact' : page, page, on: true,
  name: page[0].toUpperCase() + page.slice(1), sub: 'Offline feature',
}))
const settings = {
  lang: 'zh', port: 18425, gateway: url, lan: false, lanURLs: [],
  corsOrigins: [], allowIPs: [], builtins, redactWords: ['violet-orbit', 'mint-lantern'],
  redactAllow: [], redactRules: [], redact: true, redactModelOff: true, maskingOff: false,
}
const names = ['Claude', 'OpenAI', 'OpenRouter', 'Ollama', 'Gemini']
const providers = names.map((name, i) => ({
  id: `lab-${i}`, name: `${name} Lab`, icon: i === 0 ? 'claudecode-color' : 'generic', kind: 'vendor',
  chat: `https://lab-${i}.invalid/v1`, host: `lab-${i}.invalid`,
  models: [{ id: `model-${i}`, name: `${name} Demo`, on: true, context: 8192, output: 512 }],
  accounts: [], agents: [], key: { set: false }, ready: true, keyList: [],
}))
const models = providers.map(p => ({
  id: `${p.id}/${p.models[0].id}`, name: p.models[0].name,
  provider: p.id, providerName: p.name, icon: p.icon,
}))
const groups = ['主力组', '快速组', '本地模型'].map((name, i) => ({
  id: `pool-${i}`, name, routing: 'order', members: [models[i].id, models[i + 1].id],
  rules: [], off: [], weights: {},
}))
const gateway = { url, running: true, mine: true, models: models.length, groups: [], lanURLs: [], calls: [] }
const sample = { input: 180, output: 24, calls: 1, cost: 27.36, cacheRead: 0, cacheWrite: 0 }
const day = '2030-01-01'
const time = Date.UTC(2030, 0, 1, 9)
const usage = {
  ...sample, period: 'today', bucket: 'hour', series: [{ ...sample, label: '09', time }],
  agents: [{ ...sample, id: 'lab-client', name: 'Claude Code' }],
  models: [{ ...sample, ...models[0] }], accounts: [], callerKeys: [],
}
const item = { community: true, name: 'Offline Helper', package: '@magpie-community/offline-fixture', kind: 'provider',
  summary: { en: 'Fictional plugin for testing', zh: '离线测试插件' }, providers: ['lab-0'], npm: { weekly: 3, version: '1.0.0' } }
const fixture = {
  uiState: { 'magpie.pluginTab': 'builtin' }, settings,
  state: { settings, gateway, agents: [], profiles: [], connected: [], custom: [] },
  providers: { providers, gateway, presets: [], plugins: [], providerGroups: [], withdrawn: [] },
  groups: { groups, models, pools: [], accounts: [], templates: [], deciders: [] },
  'gateway-trace': { mine: true, totals: { requests: 128, rerouted: 2, errors: 0 }, seq: 1, routes: [], now: time },
  'usage?period=today': usage, usage,
  'usage-requests': { rows: [], total: 0, series: [] }, 'usage-quotas': [],
  'masking-summary': { n: 1, requests: 1, distinct: 1, days: [{ day, n: 1 }],
    agents: [{ name: 'lab-client', n: 1 }], providers: [{ name: 'lab-0', n: 1 }], checked: [], values: [] },
  'masking-records': [{ key: 1, t: time, n: 1, agent: 'lab-client', provider: 'lab-0', model: 'model-0', kinds: { email: 1 } }],
  'caller-keys': { keys: ['Claude Code', 'Demo client'].map((name, i) => ({
    name, id: `sample-${i}`, masked: `hidden-${i}`, models: [], accounts: [], quotas: [], mcp: [], kinds: [],
  })) },
  plugins: { plugins: [{ spec: '@offline/lab-tool', package: '@offline/lab-tool', name: 'Lab Tool', named: true, providers: ['lab-0'] }] },
  'plugins-listings': { listings: [item] }, 'plugins-builtin': builtins,
  importapps: ['alma', 'agy', 'cc-switch', 'claude-code', 'codex', 'opencode'].map(id => ({ id, name: id, path: `fixture/${id}`, items: [], found: false })),
}
writeFileSync(new URL('../ui/mock/golden.json', import.meta.url), JSON.stringify(fixture, null, 2) + '\n')

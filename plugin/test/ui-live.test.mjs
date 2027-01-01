// Real-gateway integration test for the seven-page console's backend.
//
// The built native gateway binary is not committed (gitignored); when it is
// absent the test skips cleanly. Run `node scripts/build.mjs` first. Every
// run uses a fresh temporary data directory, a temporary HOME (so Downloads
// exports never touch the user's files) and a free local port. No user data
// or real provider keys are read.
//
// Covered: masking words/rules/preview/export, provider + routing group
// creation, a real /v1/chat/completions call with live masking redaction and
// placeholder restoration, usage + archive + CSV exports, image save,
// gateway settings (LAN/CORS/key/tunnels/bare ids), the Gateway page's
// restart route (the gateway stays the one this process serves), built-in
// plugin switches, and session-read consent discovery.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import fs from 'node:fs'
import http from 'node:http'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const pluginVersion = JSON.parse(fs.readFileSync(path.resolve(here, '../plugin.json'), 'utf8')).version
const exe = process.platform === 'win32' ? path.resolve(here, '../sh.kettu/bin/kettu-gateway-win32-x64.exe') : ''
const skip = !exe || !fs.existsSync(exe) ? 'native gateway binary not built (run node scripts/build.mjs)' : false
const loopbackOnly = process.env.KETTU_TEST_LOOPBACK_ONLY === '1' ? 'isolation: real LAN and tunneling disabled' : false

function freePort() {
  return new Promise((resolve, reject) => {
    const s = net.createServer()
    s.on('error', reject)
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address()
      s.close(() => resolve(port))
    })
  })
}

function startUpstream(beforeReply) {
  const calls = []
  const server = http.createServer((req, res) => {
    let body = ''
    req.on('data', (c) => (body += c))
    req.on('end', async () => {
      calls.push({ method: req.method, url: req.url, body })
      if (req.url.startsWith('/v1/models')) {
        res.writeHead(200, { 'content-type': 'application/json' })
        res.end(JSON.stringify({ object: 'list', data: [{ id: 'mock-model', object: 'model' }] }))
        return
      }
      if (req.url.startsWith('/v1/chat/completions')) {
        if (beforeReply) await beforeReply()
        let j = {}
        try { j = JSON.parse(body) } catch { /* mock */ }
        const said = (j.messages || []).map((m) => (typeof m.content === 'string' ? m.content : JSON.stringify(m.content))).join(' | ')
        res.writeHead(200, { 'content-type': 'application/json' })
        res.end(JSON.stringify({
          id: 'chatcmpl-live', object: 'chat.completion', created: Math.floor(Date.now() / 1000),
          model: j.model || 'mock-model',
          choices: [{ index: 0, message: { role: 'assistant', content: 'echo:' + said }, finish_reason: 'stop' }],
          usage: { prompt_tokens: 12, completion_tokens: 7, total_tokens: 19 },
        }))
        return
      }
      res.writeHead(404, { 'content-type': 'application/json' })
      res.end('{"error":"not found"}')
    })
  })
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve({ server, calls, port: server.address().port })))
}

async function startGateway(opts = {}) {
  const tmp = opts.tmp || fs.mkdtempSync(path.join(os.tmpdir(), 'kettu-live-'))
  const dataDir = path.join(tmp, 'data')
  const home = path.join(tmp, 'home')
  const downloads = path.join(home, 'Downloads')
  fs.mkdirSync(path.join(dataDir, 'magpie'), { recursive: true })
  fs.mkdirSync(downloads, { recursive: true })
  const port = await freePort()
  fs.writeFileSync(path.join(dataDir, 'magpie', 'settings.json'), JSON.stringify({ port, ...(opts.settings || {}) }))
  const child = spawn(exe, ['--data', dataDir], {
    stdio: ['pipe', 'pipe', 'pipe'],
    env: {
      ...process.env,
      MAGPIE_ADDR: '',
      USERPROFILE: home,
      HOME: home,
      APPDATA: path.join(home, 'AppData', 'Roaming'),
      LOCALAPPDATA: path.join(home, 'AppData', 'Local'),
    },
  })
  let buf = ''
  let stderr = '', invalidLines = 0
  let seq = 0
  const pending = new Map()
  const rawWaiters = new Map()
  child.stdout.setEncoding('utf8')
  child.stdout.on('data', (chunk) => {
    buf += chunk
    let i
    while ((i = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, i)
      buf = buf.slice(i + 1)
      let msg
      try { msg = JSON.parse(line) } catch { invalidLines++; continue }
      if (msg?.jsonrpc !== '2.0' || Buffer.byteLength(line) > 1_000_000) invalidLines++
      if (msg.id !== undefined && pending.has(String(msg.id))) {
        const p = pending.get(String(msg.id))
        pending.delete(String(msg.id))
        if (msg.error) p.reject(new Error('native error: ' + JSON.stringify(msg.error)))
        else p.resolve(msg.result)
      } else if (msg.id !== undefined && rawWaiters.has(String(msg.id))) {
        const done = rawWaiters.get(String(msg.id))
        rawWaiters.delete(String(msg.id))
        done(msg)
      }
    }
  })
  // send raw frame; onResponse(id, cb) resolves when a response with that id
  // arrives (for requests the test cancels instead of waiting for a user).
  function send(frame) {
    child.stdin.write(JSON.stringify(frame) + '\n')
  }
  function onResponse(id, cb) {
    rawWaiters.set(String(id), cb)
  }
  child.stderr.setEncoding('utf8')
  child.stderr.on('data', (d) => { stderr += d })
  function rpc(method, params = {}, timeout = 30000) {
    return new Promise((resolve, reject) => {
      const id = 'live-' + (++seq)
      const timer = setTimeout(() => {
        pending.delete(id)
        reject(new Error(`native RPC timeout: ${method}`))
      }, timeout)
      pending.set(id, {
        resolve: (v) => { clearTimeout(timer); resolve(v) },
        reject: (e) => { clearTimeout(timer); reject(e) },
      })
      child.stdin.write(JSON.stringify({ jsonrpc: '2.0', id, method, params }) + '\n')
    })
  }
  async function httpCall(method, p, body, query) {
    const params = { method, path: p }
    if (query && Object.keys(query).length) params.query = query
    if (body !== undefined) params.body = typeof body === 'string' ? body : JSON.stringify(body)
    const r = await rpc('http.request', params)
    if (r.chunked) throw new Error('unexpected chunked response from ' + p)
    let json = null
    try { json = JSON.parse(r.body) } catch { /* non-JSON */ }
    return { status: r.status, body: r.body, json }
  }
  const deadline = Date.now() + 20000
  for (;;) {
    try {
      const r = await fetch(`http://127.0.0.1:${port}/`)
      await r.text()
      if (r.status === 200) break
    } catch { /* starting */ }
    if (child.exitCode !== null) throw new Error('gateway exited early: ' + child.exitCode)
    if (Date.now() > deadline) throw new Error('gateway did not start')
    await new Promise((r) => setTimeout(r, 120))
  }
  async function stop(keepData) {
    try { child.stdin.end() } catch { /* already closed */ }
    await new Promise((resolve) => {
      if (child.exitCode !== null) return resolve()
      const t = setTimeout(() => { try { child.kill() } catch { /* gone */ } resolve() }, 4000)
      child.once('exit', () => { clearTimeout(t); resolve() })
    })
    if (!keepData) {
      try { fs.rmSync(tmp, { recursive: true, force: true }) } catch { /* best effort */ }
    }
    assert.equal(invalidLines, 0, 'gateway stdout must contain only bounded JSON-RPC lines')
  }
  return { port, dataDir, tmp, home, downloads, http: httpCall, rpc, send, onResponse, stop, stderr: () => stderr }
}

test('real gateway: masking, providers, groups, live redaction, exports, settings and restart', { skip, timeout: 90000 }, async (t) => {
  const gw = await startGateway()
  const upstream = await startUpstream()
  try {
    await t.test('masking: rules, words, preview, allow list and word exports reach Downloads', async () => {
      const cur = await gw.http('GET', '/api/settings')
      assert.equal(cur.status, 200)
      // The console's savePrefs sends the page's settings object; patching
      // the returned settings mirrors the masking rows' saves.
      const save = await gw.http('POST', '/api/settings', {
        ...cur.json,
        redact: true,
        redactWords: ['secretword', 'termtwo'],
        redactAllow: ['AllowedWord'],
        clockZone: 'UTC',
      })
      assert.equal(save.status, 200, save.body)
      const rules = await gw.http('POST', '/api/settings/redact-rules', { rules: [{ kind: 'CUSTOM', prefix: 'sk-' }] })
      assert.equal(rules.status, 200, rules.body)
      const allow = await gw.http('POST', '/api/settings/redact-allow', { allow: ['AllowedWord', 'OtherAllowed'] })
      assert.equal(allow.status, 200, allow.body)

      const prev = await gw.http('POST', '/api/masking/preview', { text: 'hello secretword AllowedWord' })
      assert.equal(prev.status, 200)
      assert.equal(prev.json.off, false)
      assert.ok(prev.json.hits.some((h) => h.by === 'word'), 'word hit reported')
      assert.match(prev.json.text, /\{\{TERM_[a-z0-9]+\}\}/)
      assert.ok(prev.json.text.includes('AllowedWord'), 'never-mask word left as written')
      const prevRule = await gw.http('POST', '/api/masking/preview', { text: 'the key is sk-proj-ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 here' })
      assert.equal(prevRule.status, 200)
      assert.ok(prevRule.json.hits.length > 0, 'custom prefix rule hit reported: ' + prevRule.body)
      assert.ok(!prevRule.json.text.includes('sk-proj-ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789'), 'custom prefix value masked')

      const exp = await gw.http('POST', '/api/masking/words/export', { list: 'words' })
      assert.equal(exp.status, 200, exp.body)
      assert.match(exp.json.path, /magpie-masked-words\.txt$/)
      assert.equal(fs.readFileSync(path.join(gw.downloads, 'magpie-masked-words.txt'), 'utf8').trim().split(/\r?\n/).join(','), 'secretword,termtwo')
      const exp2 = await gw.http('POST', '/api/masking/words/export', { list: 'allow' })
      assert.equal(exp2.status, 200, exp2.body)
      assert.match(exp2.json.path, /magpie-never-mask\.txt$/)
      assert.ok(fs.readFileSync(path.join(gw.downloads, 'magpie-never-mask.txt'), 'utf8').includes('OtherAllowed'))

      const sum = await gw.http('GET', '/api/masking/summary', undefined, { days: '7' })
      assert.equal(sum.status, 200)
      assert.ok(Array.isArray(sum.json.days))
      const recs = await gw.http('GET', '/api/masking/records', undefined, { limit: '40' })
      assert.equal(recs.status, 200)
    })

    let providerId = ''
    await t.test('providers and routing groups: created through the console API and served by /v1/models', async () => {
      const chatBase = `http://127.0.0.1:${upstream.port}/v1`
      const saved = await gw.http('POST', '/api/provider/save', {
        name: 'Local Mock',
        chat: chatBase,
        key: 'sk-live-test',
        models: ['mock-model'],
      })
      assert.equal(saved.status, 200, saved.body)
      const list = await gw.http('GET', '/api/providers')
      assert.equal(list.status, 200)
      const p = list.json.providers.find((x) => x.name === 'Local Mock')
      assert.ok(p, 'provider listed')
      assert.equal(p.chat, chatBase)
      assert.ok(p.models.some((m) => m.id === 'mock-model'))
      providerId = p.id
      assert.ok(providerId, 'provider id present')
      let models
      for (let i = 0; i < 40; i++) {
        const r = await fetch(`http://127.0.0.1:${gw.port}/v1/models`)
        const txt = await r.text()
        if (txt.includes(`${providerId}/mock-model`)) { models = txt; break }
        await new Promise((r2) => setTimeout(r2, 100))
      }
      assert.ok(models && models.includes(`${providerId}/mock-model`), 'provider model listed by gateway')

      const grp = await gw.http('POST', '/api/groups/save', { id: 'mock-group', name: 'Mock Group', members: [`${providerId}/mock-model`] })
      assert.equal(grp.status, 200, grp.body)
      const groups = await gw.http('GET', '/api/groups')
      assert.equal(groups.status, 200)
      assert.ok(groups.json.groups.some((g) => g.id === 'mock-group' && g.members.includes(`${providerId}/mock-model`)))
      const m2 = await (await fetch(`http://127.0.0.1:${gw.port}/v1/models`)).text()
      assert.ok(m2.includes('group/mock-group'), 'routing group listed by gateway')
    })

    await t.test('live request: redaction reaches the upstream masked, the reply restores the word, usage and exports work', async () => {
      // Turn the request archive on (Usage › Requests switch) before the call.
      const archOn = await gw.http('POST', '/api/settings/archive', { on: true })
      assert.equal(archOn.status, 200, archOn.body)
      assert.equal(archOn.json.on, true)

      const chat = await fetch(`http://127.0.0.1:${gw.port}/v1/chat/completions`, {
        method: 'POST',
        headers: { 'content-type': 'application/json', authorization: 'Bearer live-key' },
        body: JSON.stringify({ model: `${providerId}/mock-model`, messages: [{ role: 'user', content: 'hello secretword here' }], stream: false }),
      })
      const chatText = await chat.text()
      assert.equal(chat.status, 200, chatText.slice(0, 300))
      const call = upstream.calls.filter((c) => c.url.startsWith('/v1/chat/completions')).at(-1)
      assert.ok(call, 'upstream received the chat call')
      assert.match(call.body, /\{\{TERM_[a-z0-9]+\}\}/, 'masked word placeholder sent upstream')
      assert.ok(!call.body.includes('secretword'), 'plain masked word never left the computer')
      assert.ok(chatText.includes('echo:'), 'mock reply came back')
      assert.ok(chatText.includes('secretword'), 'placeholder restored in the answer')
      assert.ok(!chatText.includes('{{TERM_'), 'no placeholder leaks back to the agent')

      // Usage overview, requests and CSV export (Usage › Requests Export CSV).
      await new Promise((r) => setTimeout(r, 600))
      const usage = await gw.http('GET', '/api/usage', undefined, { period: 'today' })
      assert.equal(usage.status, 200)
      const ledger = await gw.http('GET', '/api/usage/requests', undefined, { period: 'today', offset: '0', limit: '50' })
      assert.equal(ledger.status, 200, ledger.body)
      const row = (ledger.json.rows || []).find((r) => r.provider === providerId || r.model === 'mock-model' || r.requested_model === 'mock-model')
      assert.ok(row, 'usage ledger lists the call')
      const csv = await gw.http('POST', '/api/usage/requests/export?period=today', {})
      assert.equal(csv.status, 200, csv.body)
      assert.ok(csv.json.path && fs.existsSync(path.join(gw.downloads, path.basename(csv.json.path))), 'CSV saved in Downloads')

      // Request archive download (Usage request detail › Download).
      let archived = null
      for (let i = 0; i < 20 && !archived; i++) {
        const l2 = await gw.http('GET', '/api/usage/requests', undefined, { period: 'today', offset: '0', limit: '50' })
        archived = (l2.json.rows || []).map((r) => r.archive).find(Boolean) || null
        if (!archived) await new Promise((r) => setTimeout(r, 100))
      }
      assert.ok(archived, 'request archive recorded the call')
      const [date, id] = archived.split('/')
      const ax = await gw.http('POST', `/api/archive/export?date=${encodeURIComponent(date)}&id=${encodeURIComponent(id)}`, {})
      assert.equal(ax.status, 200, ax.body)
      assert.ok(fs.existsSync(path.join(gw.downloads, path.basename(ax.json.path))), 'archived call saved in Downloads')

      // Share image save (POST /api/image save), used by the routing share card.
      const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAFgwJ/lK3Q6wAAAABJRU5ErkJggg=='
      const img = await gw.http('POST', '/api/image', { action: 'save', name: 'kettu-live-test', png })
      assert.equal(img.status, 200, img.body)
      assert.ok(fs.existsSync(path.join(gw.downloads, 'kettu-live-test.png')), 'share image saved in Downloads')

      // Year in review sheet (Usage › “{year} in review”) reads /api/usage/recap.
      const recap = await gw.http('GET', '/api/usage/recap', undefined, { year: String(new Date().getFullYear()) })
      assert.equal(recap.status, 200, recap.body)
      assert.ok(typeof recap.json.calls === 'number')

      // Stats consent prompt on Usage queries /api/sessions/reads.
      const reads = await gw.http('GET', '/api/sessions/reads')
      assert.equal(reads.status, 200)
      assert.equal(typeof reads.json.asked, 'boolean')
      assert.ok(Array.isArray(reads.json.found))
    })

    await t.test('local model lookup defaults off and caller keys support create, rename, disable/enable, copy and remove', async () => {
      // A fresh config with no redactModel fields is treated as off, persisted
      // as redactModelOff so the old default never flips it back on.
      const pm = await gw.http('GET', '/api/privacy-model')
      assert.equal(pm.status, 200, pm.body)
      assert.equal(pm.json.on, false, 'local model lookup starts off')
      assert.equal(!!pm.json.chosen, false)
      const rawSettings = JSON.parse(fs.readFileSync(path.join(gw.dataDir, 'magpie', 'settings.json'), 'utf8'))
      assert.equal(rawSettings.redactModelOff, true, 'old config migrated to off')

      const list0 = await gw.http('GET', '/api/caller-keys')
      assert.equal(list0.status, 200, list0.body)
      assert.ok(Array.isArray(list0.json.keys))

      // Create: server generates a random key, returned in plaintext exactly once.
      const add = await gw.http('POST', '/api/caller-keys/add-key', { name: 'Laptop' })
      assert.equal(add.status, 200, add.body)
      const secret = add.json.secret
      assert.match(secret, /^sk-magpie-key-[0-9a-f]+$/, 'random gateway key returned')
      const made = add.json.keys.find((k) => k.name === 'Laptop')
      assert.ok(made && made.id, 'key listed')
      assert.equal('secret' in made, false, 'list never carries plaintext')

      const list1 = await gw.http('GET', '/api/caller-keys')
      assert.ok(list1.json.keys.some((k) => k.id === made.id && k.name === 'Laptop' && !k.off))
      assert.equal('secret' in list1.json.keys.find((k) => k.id === made.id), false)

      // Explicit copy returns the same plaintext (what the row's Copy button uses).
      const copied = await gw.http('POST', '/api/caller-keys/copy-key', { key: made.id })
      assert.equal(copied.status, 200, copied.body)
      assert.equal(copied.json.secret, secret)

      // The default loopback key shown in the console (kettu) still reaches /v1.
      const v1Default = await fetch(`http://127.0.0.1:${gw.port}/v1/models`, { headers: { authorization: 'Bearer kettu' } })
      const v1DefaultText = await v1Default.text()
      assert.equal(v1Default.status, 200, v1DefaultText.slice(0, 300))

      // The new key authenticates a /v1 request.
      const v1 = await fetch(`http://127.0.0.1:${gw.port}/v1/models`, { headers: { authorization: 'Bearer ' + secret } })
      const v1Text = await v1.text()
      assert.equal(v1.status, 200, v1Text.slice(0, 300))
      assert.ok(v1Text.includes('"object"'), 'models response returned')

      // Rename.
      const renamed = await gw.http('POST', '/api/caller-keys/rename-key', { key: made.id, name: 'Work laptop' })
      assert.equal(renamed.status, 200, renamed.body)
      assert.equal(renamed.json.keys.find((k) => k.id === made.id).name, 'Work laptop')

      // Disable and enable.
      const off = await gw.http('POST', '/api/caller-keys/off-key', { key: made.id })
      assert.equal(off.status, 200, off.body)
      assert.equal(off.json.keys.find((k) => k.id === made.id).off, true)
      const on = await gw.http('POST', '/api/caller-keys/on-key', { key: made.id })
      assert.equal(on.status, 200, on.body)
      assert.equal(!!on.json.keys.find((k) => k.id === made.id).off, false)

      // Persisted to the gateway data directory.
      const stored = JSON.parse(fs.readFileSync(path.join(gw.dataDir, 'magpie', 'caller-keys.json'), 'utf8'))
      assert.ok(stored.some((k) => k.id === made.id && k.name === 'Work laptop'), 'caller-keys.json holds the renamed key')

      // Remove/revoke.
      const removed = await gw.http('POST', '/api/caller-keys/remove-key', { key: made.id })
      assert.equal(removed.status, 200, removed.body)
      assert.ok(!removed.json.keys.some((k) => k.id === made.id), 'removed key is gone')
    })

    await t.test('gateway settings enable LAN sharing and tunnels', { skip: loopbackOnly }, async () => {
      for (const p of ['/api/settings/lan', '/api/settings/tunnels']) {
        const r = await gw.http('POST', p, { on: true })
        assert.equal(r.status, 200, p + ': ' + r.body)
      }
      const after = await gw.http('GET', '/api/settings')
      assert.equal(after.json.lan, true)
      assert.equal(after.json.tunnels, true)
      // Turning LAN sharing on creates the gateway's own default sharing key.
      const sharedKeys = await gw.http('GET', '/api/caller-keys')
      assert.equal(sharedKeys.status, 200, sharedKeys.body)
      assert.ok(sharedKeys.json.keys.some((k) => k.lan === true), 'default sharing key listed after LAN on')
    })

    await t.test('gateway settings persist and the Restart button really restarts this process gateway', async () => {
      for (const [p, body] of [
        ['/api/settings/cors', { origins: ['http://localhost:3000'] }],
        ['/api/settings/localkey', { on: true }],
        ['/api/settings/bare-ids', { on: true, only: false }],
      ]) {
        const r = await gw.http('POST', p, body)
        assert.equal(r.status, 200, p + ': ' + r.body)
      }
      const after = await gw.http('GET', '/api/settings')
      assert.deepEqual(after.json.corsOrigins, ['http://localhost:3000'])
      assert.equal(after.json.localKey, true)
      assert.equal(after.json.bareModelIDs, true)

      const before = await gw.http('GET', '/api/providers')
      assert.equal(before.json.gateway.running, true)
      assert.equal(before.json.gateway.mine, true)
      // Regression: the vendored restart path started a second listener on
      // the held port, failed, and cleared served so the page said another
      // gateway served it (mine=false, Restart button gone). The Kettu
      // runner must stop the real gateway and start a fresh one as ours.
      const restart = await gw.http('POST', '/api/gateway/restart', {})
      assert.equal(restart.status, 200, restart.body)
      assert.equal(restart.json.ok, true, 'restart answered ok: ' + restart.body)
      const post = await gw.http('GET', '/api/providers')
      assert.equal(post.status, 200)
      assert.equal(post.json.gateway.running, true, 'gateway running after restart')
      assert.equal(post.json.gateway.mine, true, 'the restarted gateway is still the one this process serves')
      const root = await fetch(`http://127.0.0.1:${gw.port}/`)
      await root.text()
      assert.equal(root.status, 200, 'gateway answers on its port after restart')
    })

    await t.test('plugins built-in list and switches work through the gateway API', async () => {
      const list = await gw.http('GET', '/api/plugins/builtin')
      assert.equal(list.status, 200)
      assert.ok(Array.isArray(list.json) && list.json.length >= 10)
      const target = list.json.find((b) => b.id === 'otel') || list.json[0]
      assert.ok(target && target.on)
      const off = await gw.http('POST', '/api/plugins/builtin', { id: 'otel', on: false })
      assert.equal(off.status, 200, off.body)
      const offList = Array.isArray(off.json) ? off.json : await gw.http('GET', '/api/plugins/builtin').then((r) => r.json)
      assert.equal(offList.find((b) => b.id === 'otel').on, false)
      const on = await gw.http('POST', '/api/plugins/builtin', { id: 'otel', on: true })
      assert.equal(on.status, 200, on.body)
      const onList = Array.isArray(on.json) ? on.json : await gw.http('GET', '/api/plugins/builtin').then((r) => r.json)
      assert.equal(onList.find((b) => b.id === 'otel').on, true)
    })

    await t.test('Tier 3 native bridge: real LAN interfaces', { skip: loopbackOnly }, async () => {
      // bridge.lan lists the real interfaces and addresses on the gateway port.
      const lan = await gw.rpc('bridge.lan', {})
      assert.equal(typeof lan.hostname, 'string')
      assert.ok(Array.isArray(lan.interfaces))
      assert.ok(Array.isArray(lan.addresses))
      assert.ok(lan.addresses.length >= 1, 'this machine has at least one LAN IPv4: ' + JSON.stringify(lan.addresses))
      assert.equal(lan.gatewayPort, gw.port)
      assert.equal(lan.primary, lan.addresses[0].address)
      assert.equal(lan.primaryUrl, `http://${lan.addresses[0].address}:${gw.port}`)
      assert.equal(lan.lanEnabled, true, 'the earlier settings subtest turned LAN sharing on')
      // gateway.status carries the same network block.
      const st = await gw.rpc('gateway.status', {})
      assert.ok(st.network && st.network.primary === lan.primary, 'gateway.status.network = ' + JSON.stringify(st.network))
      assert.ok(st.network.addresses.some((a) => a.address === lan.primary && a.kind === 'local'))
      assert.equal(st.lanEnabled, true)
      // exportInfo keeps its 0.2.x contract: LAN URLs while sharing is on.
      const expOn = await gw.rpc('bridge.exportInfo', { protocol: 'anthropic' })
      assert.ok(Array.isArray(expOn.lanUrls) && expOn.lanUrls.length >= 1, 'lanUrls while LAN is on: ' + JSON.stringify(expOn.lanUrls))
      assert.ok(expOn.lanUrls.every((u) => u.startsWith('http://') && u.endsWith(':' + gw.port)))
    })

    await t.test('Tier 3 native bridge: capabilities, saveFile/readFile and openPath', async () => {
      const caps = await gw.rpc('bridge.capabilities', {})
      assert.equal(caps.tier, 3)
      assert.equal(caps.platform, 'windows')
      assert.equal(caps.saveFile, true)
      assert.equal(caps.readFile, true)
      assert.equal(caps.revealPath, true)
      assert.equal(caps.lanInfo, true)
      assert.ok(Array.isArray(caps.dialogs) && caps.dialogs.includes('windows-shell'), 'Windows picker backend listed: ' + JSON.stringify(caps.dialogs))

      // bridge.saveFile: writes text and base64 to the chosen path, refuses
      // overwrite without overwrite:true, refuses a missing folder.
      const outDir = path.join(gw.tmp, 'native-out')
      fs.mkdirSync(outDir, { recursive: true })
      const txt = path.join(outDir, 'words.txt')
      const saved = await gw.rpc('bridge.saveFile', { path: txt, text: 'alpha\nbeta\n' })
      assert.equal(saved.ok, true)
      assert.equal(saved.bytes, 11)
      assert.equal(saved.overwritten, false)
      assert.equal(fs.readFileSync(txt, 'utf8'), 'alpha\nbeta\n')
      let conflict = null
      try { await gw.rpc('bridge.saveFile', { path: txt, text: 'x' }) } catch (e) { conflict = e }
      assert.ok(conflict && /-32001|exists/.test(String(conflict.message)), 'second save refused: ' + (conflict && conflict.message))
      const over = await gw.rpc('bridge.saveFile', { path: txt, text: 'x', overwrite: true })
      assert.equal(over.overwritten, true)
      assert.equal(fs.readFileSync(txt, 'utf8'), 'x')
      const png = Buffer.from('89504e470d0a1a0a00ff', 'hex')
      const bin = path.join(outDir, 'card.png')
      await gw.rpc('bridge.saveFile', { path: bin, base64: png.toString('base64') })
      assert.deepEqual(fs.readFileSync(bin), png)
      let missing = null
      try { await gw.rpc('bridge.saveFile', { path: path.join(outDir, 'no-such', 'a.txt'), text: 'x' }) } catch (e) { missing = e }
      assert.ok(missing && /-32002|does not exist/.test(String(missing.message)), 'missing folder refused: ' + (missing && missing.message))

      // bridge.readFile reads back text / base64; a folder or missing file errors.
      const rd = await gw.rpc('bridge.readFile', { path: txt })
      assert.equal(rd.ok, true)
      assert.equal(rd.text, 'x')
      const rb = await gw.rpc('bridge.readFile', { path: bin, as: 'base64' })
      assert.equal(Buffer.from(rb.base64, 'base64').toString('hex'), png.toString('hex'))

      // bridge.openPath checks the path exists (the shell reveal is not run in
      // the test host: a missing path is refused before any process starts).
      let noPath = null
      try { await gw.rpc('bridge.openPath', { path: path.join(outDir, 'nope') }) } catch (e) { noPath = e }
      assert.ok(noPath && /-32002|does not exist/.test(String(noPath.message)), 'openPath missing: ' + (noPath && noPath.message))
      let emptyPath = null
      try { await gw.rpc('bridge.openPath', { path: '' }) } catch (e) { emptyPath = e }
      assert.ok(emptyPath && /-32602|required/.test(String(emptyPath.message)), 'openPath empty: ' + (emptyPath && emptyPath.message))
    })

    await t.test('escaped file replies respect the wire limit without exposing content on stderr', async () => {
      const file = path.join(gw.tmp, 'wire.txt')
      const marker = 'private-wire-marker'
      const text = marker + '\n"目录"\r\n'
      fs.writeFileSync(file, text)
      assert.ok((await gw.rpc('bridge.readFile', { path: file })).text === text)
      fs.writeFileSync(file, text.repeat(40000))
      await assert.rejects(gw.rpc('bridge.readFile', { path: file }, 5000), /1 MB/)
      assert.equal((await gw.rpc('bridge.capabilities')).version, pluginVersion)
      assert.ok(!gw.stderr().includes(marker), 'file contents reached the gateway log')
    })

    // The default suite exercises the same route and cancel frame with
    // fakeDialogs in TestServePickerCancellation. Never pop UI in CI.
    await t.test('Tier 3 folder picker: the real /api/plugins/choose route opens and can be cancelled', {
      skip: process.env.KETTU_TEST_REAL_DIALOG !== '1' && 'interactive: set KETTU_TEST_REAL_DIALOG=1 to opt in',
    }, async () => {
      const id = 'live-choose'
      const choose = new Promise((resolve, reject) => {
        const timer = setTimeout(() => reject(new Error('folder picker route did not answer')), 20000)
        gw.onResponse(id, (msg) => {
          clearTimeout(timer)
          if (msg.error) reject(new Error(JSON.stringify(msg.error)))
          else resolve(msg.result)
        })
        gw.send({ jsonrpc: '2.0', id, method: 'http.request', params: { method: 'POST', path: '/api/plugins/choose', body: '{}' } })
        setTimeout(() => gw.send({ jsonrpc: '2.0', method: 'cancel', params: { id } }), 1500)
      })
      const res = await choose
      assert.ok(res && res.status === 200, 'choose route answered: ' + JSON.stringify(res && { status: res.status, body: res.body && res.body.slice(0, 200) }))
      const body = JSON.parse(res.body)
      assert.equal(body.dir, '', 'cancelled picker answers the empty folder')
      // The bridge is still alive and the picker usable afterwards.
      const caps = await gw.rpc('bridge.capabilities', {})
      assert.equal(caps.tier, 3)
    })
  } finally {
    await new Promise((r) => upstream.server.close(r))
    await gw.stop()
  }
})

test('real gateway: local model default and caller keys persist across process restarts', { skip, timeout: 60000 }, async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'kettu-live-restart-'))
  let gw
  try {
    // 1. Old config with no redact model fields: off by default, and a key is created.
    gw = await startGateway({ tmp, settings: {} })
    const first = await gw.http('GET', '/api/privacy-model')
    assert.equal(first.status, 200, first.body)
    assert.equal(first.json.on, false, 'default off on a legacy config')
    const add = await gw.http('POST', '/api/caller-keys/add-key', { name: 'Persisted' })
    assert.equal(add.status, 200, add.body)
    const secret = add.json.secret
    assert.ok(secret && add.json.keys.some((k) => k.name === 'Persisted'))
    await gw.stop(true)

    // 2. Explicit on survives restart, and the key list persisted on disk.
    gw = await startGateway({ tmp, settings: { redactModel: true } })
    const second = await gw.http('GET', '/api/privacy-model')
    assert.equal(second.status, 200, second.body)
    assert.equal(second.json.on, true, 'explicit on is kept across restart')
    assert.equal(second.json.chosen, true)
    const keys = await gw.http('GET', '/api/caller-keys')
    assert.equal(keys.status, 200, keys.body)
    const kept = keys.json.keys.find((k) => k.name === 'Persisted')
    assert.ok(kept, 'caller key survives a process restart')
    assert.equal('secret' in kept, false, 'persisted list holds no plaintext')
    const copy = await gw.http('POST', '/api/caller-keys/copy-key', { key: kept.id })
    assert.equal(copy.json.secret, secret, 'same key secret readable again on demand')
    const v1 = await fetch(`http://127.0.0.1:${gw.port}/v1/models`, { headers: { authorization: 'Bearer ' + secret } })
    assert.equal(v1.status, 200, (await v1.text()).slice(0, 200))
    await gw.stop(true)

    // 3. Explicit off stays off after restart too.
    gw = await startGateway({ tmp, settings: { redactModelOff: true } })
    const third = await gw.http('GET', '/api/privacy-model')
    assert.equal(third.status, 200, third.body)
    assert.equal(third.json.on, false, 'explicit off is kept across restart')
    await gw.stop(true)
    gw = null
  } finally {
    if (gw) await gw.stop(true)
    try { fs.rmSync(tmp, { recursive: true, force: true }) } catch { /* best effort */ }
  }
})


test('restart withdraws status and export during drain, failed bind and recovery', { skip, timeout: 45000 }, async () => {
  const gw = await startGateway()
  const started = Promise.withResolvers(), drain = Promise.withResolvers()
  const upstream = await startUpstream(() => { started.resolve(); return drain.promise })
  const blocker = net.createServer(socket => socket.destroy())
  try {
    const saved = await gw.http('POST', '/api/provider/save', {
      name: 'Drain Mock', chat: 'http://127.0.0.1:' + upstream.port + '/v1', key: 'fixture', models: ['mock-model'],
    })
    assert.equal(saved.status, 200)
    const { id } = (await gw.http('GET', '/api/providers')).json.providers.find(p => p.name === 'Drain Mock')
    const chat = fetch('http://127.0.0.1:' + gw.port + '/v1/chat/completions', {
      method: 'POST', headers: { 'content-type': 'application/json', authorization: 'Bearer fixture' },
      body: JSON.stringify({ model: id + '/mock-model', messages: [{ role: 'user', content: 'hold' }] }),
    }).then(async res => { await res.text(); return res.status })
    await Promise.race([started.promise, chat.then(status => assert.fail('unexpected early response ' + status))])
    let restarted = false
    const pending = gw.http('POST', '/api/gateway/restart', {}).finally(() => { restarted = true })
    const deadline = Date.now() + 5000
    while ((await gw.rpc('gateway.status')).running) {
      if (Date.now() >= deadline) assert.fail('listener still advertised during drain')
      await new Promise(resolve => setTimeout(resolve, 25))
    }
    await assert.rejects(gw.rpc('bridge.exportInfo'), /not listening/)
    assert.equal(restarted, false, 'existing request still draining')
    // Claim the old port only after Shutdown has stopped accepting connections.
    for (;;) {
      try {
        await new Promise((resolve, reject) => {
          blocker.once('error', reject)
          blocker.listen(gw.port, '127.0.0.1', resolve)
        })
        break
      } catch (err) {
        if (err.code !== 'EADDRINUSE' || Date.now() >= deadline) throw err
        await new Promise(resolve => setTimeout(resolve, 25))
      }
    }
    drain.resolve()
    assert.equal(await chat, 200)
    assert.equal((await pending).json.ok, false)
    assert.equal((await gw.rpc('gateway.status')).running, false)
    await assert.rejects(gw.rpc('bridge.exportInfo'), /not listening/)
    await new Promise(resolve => blocker.close(resolve))
    assert.equal((await gw.http('POST', '/api/gateway/restart', {})).json.ok, true)
    const state = await gw.rpc('gateway.status')
    assert.equal(state.running, true)
    assert.equal((await gw.rpc('bridge.exportInfo')).provider.baseUrl, state.baseUrl)
  } finally {
    drain.resolve()
    if (blocker.listening) blocker.close()
    upstream.server.close()
    await gw.stop()
  }
})

test('provider Save probes leave both stores free and cannot apply a stale result', { skip, timeout: 35000 }, async () => {
  const gw = await startGateway()
  const entered = new Map(), waiting = new Map(), calls = []
  const relay = http.createServer((req, res) => {
    if (req.url !== '/v1/models') { res.writeHead(404).end(); return }
    const key = req.headers.authorization?.replace('Bearer ', '')
    calls.push(key)
    if (key === 'fixture-refused') { res.writeHead(403).end(); return }
    const reply = () => res.end(JSON.stringify({ data: [{ id: `${key}-model` }] }))
    if (!entered.has(key)) { reply(); return }
    const closed = Promise.withResolvers()
    res.on('close', closed.resolve)
    waiting.set(key, reply)
    entered.get(key).resolve(closed)
  })
  await new Promise(resolve => relay.listen(0, '127.0.0.1', resolve))
  const bounded = async (promise, message, timeout = 2500) => {
    let timer
    try {
      return await Promise.race([promise, new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error(message)), timeout)
      })])
    } finally { clearTimeout(timer) }
  }
  const hold = key => {
    const signal = Promise.withResolvers()
    entered.set(key, signal)
    return bounded(signal.promise, `${key} probe did not start`, 10000)
  }
  const body = (key, extra = {}) => ({
    id: 'relay-save', name: 'Relay save', chat: `http://127.0.0.1:${relay.address().port}/v1`,
    models: ['typed-model'], key, ...extra,
  })
  const save = (key, extra) => gw.http('POST', '/api/provider/save', body(key, extra))
  const ok = result => assert.equal(result.status, 200, result.body)
  const stored = () => JSON.parse(fs.readFileSync(path.join(gw.dataDir, 'magpie', 'providers.json'), 'utf8'))
  const limits = () => JSON.parse(fs.readFileSync(path.join(gw.dataDir, 'magpie', 'settings.json'), 'utf8')).modelOutputs
  const live = path.join(gw.dataDir, 'magpie', 'models', 'relay-save.json')
  const settings = () => gw.http('GET', '/api/settings')
  try {
    // The HTTP listener can start before the bridge. Time only the save probe.
    ok(await settings())
    for (const [i, key] of ['fixture-added', 'fixture-replaced'].entries()) {
      const probing = hold(key)
      const pending = save(key, { new: i === 0, outputs: { '*': 100 } })
      await Promise.race([probing, pending.then(r => assert.fail(`Save returned before probe (HTTP ${r.status})`))])
      const origins = [`http://localhost:${22000 + i}`]
      ok(await bounded(gw.http('POST', '/api/settings/cors', { origins }), 'settings save queued behind provider Save probe'))
      ok(await bounded(gw.http('POST', '/api/groups/save', {
        id: 'edit-during-save', name: `Edit ${i}`, members: ['relay-save/typed-model'],
      }), 'group save queued behind provider Save probe'))
      assert.deepEqual((await settings()).json.corsOrigins, origins)
      assert.equal(stored().groups.find(g => g.id === 'edit-during-save').name, `Edit ${i}`)
      if (i === 0) {
        // A settings-only provider save must win even if it leaves Edited intact.
        ok(await bounded(save(key, { outputs: { '*': 222 } }), 'new limit queued behind provider Save probe'))
        waiting.get(key)()
        ok(await pending)
        assert.equal(limits()['relay-save/*'], 222)
        assert.ok(fs.readFileSync(live, 'utf8').includes(`${key}-model`), 'new provider list was not published')
      } else {
        // The later save must commit before its fetch waits for the earlier round.
        const newer = save('fixture-newer', { name: 'Newer edit', listOff: true })
        const deadline = Date.now() + 2500
        while (stored().providers.find(p => p.id === 'relay-save').key !== 'fixture-newer') {
          assert.ok(Date.now() < deadline, 'newer save could not commit during old probe')
          await new Promise(resolve => setTimeout(resolve, 20))
        }
        waiting.get(key)()
        ok(await pending)
        ok(await newer)
        const p = stored().providers.find(p => p.id === 'relay-save')
        assert.equal(p.key, 'fixture-newer')
        assert.equal(p.name, 'Newer edit')
        assert.equal(limits()['relay-save/*'], 222, 'superseded probe changed the newer settings')
        assert.ok(!fs.existsSync(live) || !fs.readFileSync(live, 'utf8').includes(`${key}-model`), 'the old probe published a stale model')
      }
    }
    ok(await save('fixture-refused', { listOff: false }))
    assert.equal(stored().providers.find(p => p.id === 'relay-save').key, 'fixture-refused', 'probe refusal must not undo the local save')

    const probing = hold('fixture-cancel')
    const result = new Promise(resolve => gw.onResponse('cancel-save', resolve))
    gw.send({ jsonrpc: '2.0', id: 'cancel-save', method: 'http.request', params: {
      method: 'POST', path: '/api/provider/save', body: JSON.stringify(body('fixture-cancel')),
    } })
    const closed = await probing
    gw.send({ jsonrpc: '2.0', method: 'cancel', params: { id: 'cancel-save' } })
    assert.match((await bounded(result, 'no aborted Save response')).error?.message, /cancel/i)
    await bounded(closed.promise, 'provider did not stop the canceled probe')
    assert.equal(stored().providers.find(p => p.id === 'relay-save').key, 'fixture-cancel', 'cancel leaves the already committed local save')
    assert.deepEqual(calls, ['fixture-added', 'fixture-replaced', 'fixture-refused', 'fixture-cancel'])
  } finally {
    relay.closeAllConnections()
    await new Promise(resolve => relay.close(resolve))
    await gw.stop()
  }
})

test('concurrent port and CORS updates keep both values and move the actual listener', { skip, timeout: 40000 }, async () => {
  const gw = await startGateway()
  try {
    const port = await freePort()
    const origins = ['http://localhost:31991']
    const updates = await Promise.all([
      gw.http('POST', '/api/settings/port', { port }),
      gw.http('POST', '/api/settings/cors', { origins }),
    ])
    for (const result of updates) assert.equal(result.status, 200)
    const prefs = (await gw.http('GET', '/api/settings')).json
    assert.equal(prefs.port, port)
    assert.deepEqual(prefs.corsOrigins, origins)
    const st = await gw.rpc('gateway.status')
    assert.equal(st.running, true)
    assert.equal(st.port, port)
    assert.equal(st.baseUrl, `http://127.0.0.1:${port}`)
    assert.equal((await gw.rpc('bridge.exportInfo')).provider.baseUrl, st.baseUrl)
    const res = await fetch(st.baseUrl + '/')
    await res.text()
    assert.equal(res.status, 200)
  } finally { await gw.stop() }
})

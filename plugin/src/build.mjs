#!/usr/bin/env node
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const pluginRoot = path.resolve(__dirname, '..')
const outPath = path.join(pluginRoot, 'sh.kettu', 'main.js')

const MODULES = [
  ['./utils', path.join(__dirname, 'utils.js')],
  ['./chunk', path.join(__dirname, 'chunk.js')],
  ['./rpc-client', path.join(__dirname, 'rpc-client.js')],
  ['./event-queue', path.join(__dirname, 'event-queue.js')],
  ['./bridge', path.join(__dirname, 'bridge.js')],
  ['./host-bridge', path.join(__dirname, 'host-bridge.js')],
  ['./views', path.join(__dirname, 'views.js')],
  ['./index', path.join(__dirname, 'index.js')],
]

const LF = String.fromCharCode(10)
const CRLF = String.fromCharCode(13, 10)

const lines = [
  "'use strict';",
  '// Built from plugin/src/* by plugin/src/build.mjs — QuickJS Wasm compatible CommonJS bundle.',
  ';(function () {',
  '  var __modules = Object.create(null)',
  '  var __cache = Object.create(null)',
  '  function __require(id) {',
  '    if (__cache[id]) return __cache[id].exports',
  '    var factory = __modules[id]',
  '    if (!factory) throw new Error("Module not found: " + id)',
  '    var mod = { exports: {} }',
  '    __cache[id] = mod',
  '    factory(__require, mod, mod.exports)',
  '    return mod.exports',
  '  }',
  '',
]

for (const [id, filePath] of MODULES) {
  const src = fs.readFileSync(filePath, 'utf8').split(CRLF).join(LF)
  lines.push(`  __modules[${JSON.stringify(id)}] = function (require, module, exports) {`)
  lines.push(src.endsWith(LF) ? src.slice(0, -1) : src)
  lines.push('  }')
  lines.push('')
}

lines.push('  var entry = __require("./index")')
lines.push('  if (typeof module !== "undefined" && module && module.exports) {')
lines.push('    module.exports = entry')
lines.push('  }')
lines.push('})()')
lines.push('')

const bundle = lines.join(LF)
fs.mkdirSync(path.dirname(outPath), { recursive: true })
fs.writeFileSync(outPath, bundle, 'utf8')

const bytes = Buffer.byteLength(bundle, 'utf8')
const MAX_BYTES = 256 * 1024
if (bytes > MAX_BYTES) {
  console.error(`Bundle too large: ${bytes} bytes (max ${MAX_BYTES})`)
  process.exit(1)
}
console.log(`Built ${path.relative(pluginRoot, outPath)} (${bytes} bytes)`)

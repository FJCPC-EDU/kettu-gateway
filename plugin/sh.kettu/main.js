'use strict';
// Built from plugin/src/* by plugin/src/build.mjs — QuickJS Wasm compatible CommonJS bundle.
;(function () {
  var __modules = Object.create(null)
  var __cache = Object.create(null)
  function __require(id) {
    if (__cache[id]) return __cache[id].exports
    var factory = __modules[id]
    if (!factory) throw new Error("Module not found: " + id)
    var mod = { exports: {} }
    __cache[id] = mod
    factory(__require, mod, mod.exports)
    return mod.exports
  }

  __modules["./utils"] = function (require, module, exports) {
'use strict'

function isZh(locale) {
  return typeof locale === 'string' && locale.toLowerCase().indexOf('zh') === 0
}

function t(locale, en, zh) {
  return isZh(locale) ? zh : en
}

function normalizeOrigin(raw) {
  if (typeof raw !== 'string') return ''
  var trimmed = raw.trim()
  if (!trimmed) return ''
  var lower = trimmed.toLowerCase()
  var prefixLen = 0
  if (lower.indexOf('http://') === 0) {
    prefixLen = 7
  } else if (lower.indexOf('https://') === 0) {
    prefixLen = 8
  } else {
    return ''
  }
  var rest = trimmed.slice(prefixLen)
  var cut = rest.length
  for (var i = 0; i < rest.length; i++) {
    var ch = rest.charAt(i)
    if (ch === '/' || ch === '?' || ch === '#') {
      cut = i
      break
    }
  }
  var host = rest.slice(0, cut)
  if (!host) return ''
  return trimmed.slice(0, prefixLen + cut).toLowerCase()
}

function getScheme(url) {
  if (typeof url !== 'string') return ''
  var trimmed = url.trim()
  var colon = trimmed.indexOf(':')
  if (colon <= 0) return ''
  var scheme = trimmed.slice(0, colon)
  if (!/^[a-zA-Z][a-zA-Z0-9+.-]*$/.test(scheme)) return ''
  return scheme.toLowerCase()
}

function isOwnPluginProvider(provider) {
  if (!provider || provider.kind !== 'plugin' || typeof provider.id !== 'string') return false
  return /(?:^|-)kettu-gateway-(?:anthropic|chat|responses|gemini)$/.test(provider.id)
}

function formatStatusLine(state, locale) {
  if (!state || !state.running) {
    return t(locale, 'Stopped', '已停止')
  }
  var port = typeof state.port === 'number' ? ':' + state.port : ''
  var count =
    typeof state.modelCount === 'number'
      ? state.modelCount
      : Array.isArray(state.models)
        ? state.models.length
        : null
  if (count !== null) {
    return t(
      locale,
      'Running · ' + port + ' · ' + count + (count === 1 ? ' model' : ' models'),
      '运行中 · ' + port + ' · ' + count + ' 个模型',
    )
  }
  return t(locale, 'Running · ' + port, '运行中 · ' + port)
}

function makeRpcError(code, message, data) {
  var err = { code: code, message: String(message || 'Unknown error') }
  if (data !== undefined) err.data = data
  return err
}

// isRpcLikeError: an error object that already carries a JSON-RPC code, such
// as one the Kettu host rejected a call with. Host errors are normally plain
// Error objects, which normalizeError wraps with the fallback code.
function isRpcLikeError(err) {
  return !!err && typeof err === 'object' && typeof err.code === 'number' && typeof err.message === 'string'
}

function normalizeError(err, fallbackCode) {
  if (err && typeof err === 'object' && typeof err.code === 'number' && typeof err.message === 'string') {
    return makeRpcError(err.code, err.message, err.data)
  }
  var msg = err && typeof err.message === 'string' ? err.message : String(err || 'Unknown error')
  return makeRpcError(typeof fallbackCode === 'number' ? fallbackCode : -32000, msg)
}

// UTF-8 byte length of a JS string (Unicode scalar values; lone surrogates
// count as the 3-byte U+FFFD that JSON / UTF-8 encoders emit).
function utf8ByteLength(str) {
  if (typeof str !== 'string') str = String(str)
  var total = 0
  for (var i = 0; i < str.length; i++) {
    var c = str.charCodeAt(i)
    if (c < 0x80) {
      total += 1
    } else if (c < 0x800) {
      total += 2
    } else if (c >= 0xd800 && c <= 0xdbff && i + 1 < str.length) {
      var next = str.charCodeAt(i + 1)
      if (next >= 0xdc00 && next <= 0xdfff) {
        total += 4
        i++
      } else {
        total += 3
      }
    } else {
      total += 3
    }
  }
  return total
}

function isPlainObject(value) {
  return !!value && typeof value === 'object' && !Array.isArray(value)
}

function copyOwn(dst, src) {
  if (!src || typeof src !== 'object') return dst
  var keys = Object.keys(src)
  for (var i = 0; i < keys.length; i++) {
    dst[keys[i]] = src[keys[i]]
  }
  return dst
}

module.exports = {
  isZh: isZh,
  t: t,
  normalizeOrigin: normalizeOrigin,
  getScheme: getScheme,
  isOwnPluginProvider: isOwnPluginProvider,
  formatStatusLine: formatStatusLine,
  makeRpcError: makeRpcError,
  isRpcLikeError: isRpcLikeError,
  normalizeError: normalizeError,
  utf8ByteLength: utf8ByteLength,
  isPlainObject: isPlainObject,
  copyOwn: copyOwn,
}
  }

  __modules["./chunk"] = function (require, module, exports) {
'use strict'

var utils = require('./utils')
var rpcMod = require('./rpc-client')

// Native bridge http.chunk answers base64 of up to 384 KiB raw bytes
// (512 KiB base64). The page expects UTF-8 text chunks, up to 512 KiB each.
var NATIVE_CHUNK_RAW = 384 * 1024
var MAX_TRANSFERS = 64
var EMPTY_BYTES = new Uint8Array(0)

var B64_ALPHABET = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/'
var B64_LOOKUP = new Int16Array(128)
;(function () {
  var i
  for (i = 0; i < 128; i++) B64_LOOKUP[i] = -1
  for (i = 0; i < B64_ALPHABET.length; i++) B64_LOOKUP[B64_ALPHABET.charCodeAt(i)] = i
})()

function isBase64String(str) {
  if (typeof str !== 'string') return false
  if (str.length === 0) return true
  if (str.length % 4 !== 0) return false
  var pad = 0
  var last = str.charCodeAt(str.length - 1)
  if (last === 61) {
    pad++
    if (str.length > 1 && str.charCodeAt(str.length - 2) === 61) pad++
  }
  var end = str.length - pad
  if (end < 0) return false
  for (var i = 0; i < end; i++) {
    var c = str.charCodeAt(i)
    if (c >= 128 || B64_LOOKUP[c] < 0) return false
  }
  // Only the two final characters may be '='.
  for (var j = end; j < str.length; j++) {
    if (str.charCodeAt(j) !== 61) return false
  }
  return true
}

function base64ToBytes(str) {
  if (!isBase64String(str)) return null
  var len = str.length
  if (len === 0) return new Uint8Array(0)
  var pad = 0
  if (str.charCodeAt(len - 1) === 61) {
    pad++
    if (str.charCodeAt(len - 2) === 61) pad++
  }
  var outLen = (len / 4) * 3 - pad
  var out = new Uint8Array(outLen)
  var o = 0
  for (var i = 0; i < len; i += 4) {
    var a = B64_LOOKUP[str.charCodeAt(i)]
    var b = B64_LOOKUP[str.charCodeAt(i + 1)]
    var c2 = str.charCodeAt(i + 2)
    var c3 = str.charCodeAt(i + 3)
    var c = c2 === 61 ? 0 : B64_LOOKUP[c2]
    var d = c3 === 61 ? 0 : B64_LOOKUP[c3]
    var n = (a << 18) | (b << 12) | (c << 6) | d
    if (o < outLen) out[o++] = (n >> 16) & 255
    if (o < outLen) out[o++] = (n >> 8) & 255
    if (o < outLen) out[o++] = n & 255
  }
  return out
}

function bytesToBase64(bytes) {
  var len = bytes.length
  var parts = []
  for (var i = 0; i < len; i += 3) {
    var b0 = bytes[i]
    var b1 = i + 1 < len ? bytes[i + 1] : 0
    var b2 = i + 2 < len ? bytes[i + 2] : 0
    parts.push(B64_ALPHABET.charAt(b0 >> 2))
    parts.push(B64_ALPHABET.charAt(((b0 & 3) << 4) | (b1 >> 4)))
    parts.push(i + 1 < len ? B64_ALPHABET.charAt(((b1 & 15) << 2) | (b2 >> 6)) : '=')
    parts.push(i + 2 < len ? B64_ALPHABET.charAt(b2 & 63) : '=')
  }
  return parts.join('')
}

function utf8Encode(str) {
  var out = []
  var n = str.length
  for (var i = 0; i < n; i++) {
    var code = str.charCodeAt(i)
    if (code < 0x80) {
      out.push(code)
    } else if (code < 0x800) {
      out.push(0xc0 | (code >> 6), 0x80 | (code & 0x3f))
    } else if (code >= 0xd800 && code <= 0xdbff && i + 1 < n) {
      var next = str.charCodeAt(i + 1)
      if (next >= 0xdc00 && next <= 0xdfff) {
        var cp = 0x10000 + ((code - 0xd800) << 10) + (next - 0xdc00)
        out.push(
          0xf0 | (cp >> 18),
          0x80 | ((cp >> 12) & 0x3f),
          0x80 | ((cp >> 6) & 0x3f),
          0x80 | (cp & 0x3f),
        )
        i++
      } else {
        out.push(0xef, 0xbf, 0xbd)
      }
    } else if (code >= 0xdc00 && code <= 0xdfff) {
      out.push(0xef, 0xbf, 0xbd)
    } else {
      out.push(0xe0 | (code >> 12), 0x80 | ((code >> 6) & 0x3f), 0x80 | (code & 0x3f))
    }
  }
  return new Uint8Array(out)
}

function decodeUtf8Bytes(bytes) {
  var n = bytes.length
  var parts = []
  var codes = []
  function flush() {
    if (codes.length > 0) {
      parts.push(String.fromCharCode.apply(null, codes))
      codes = []
    }
  }
  var i = 0
  while (i < n) {
    var b = bytes[i]
    var cp = 0
    var need = 0
    if (b < 0x80) {
      cp = b
      need = 1
    } else if ((b & 0xe0) === 0xc0) {
      cp = b & 0x1f
      need = 2
    } else if ((b & 0xf0) === 0xe0) {
      cp = b & 0x0f
      need = 3
    } else if ((b & 0xf8) === 0xf0) {
      cp = b & 0x07
      need = 4
    } else {
      codes.push(0xfffd)
      i++
      if (codes.length >= 4096) flush()
      continue
    }
    if (i + need > n) {
      codes.push(0xfffd)
      i++
      if (codes.length >= 4096) flush()
      continue
    }
    var ok = true
    for (var k = 1; k < need; k++) {
      var cb = bytes[i + k]
      if ((cb & 0xc0) !== 0x80) {
        ok = false
        break
      }
      cp = (cp << 6) | (cb & 0x3f)
    }
    if (!ok) {
      codes.push(0xfffd)
      i++
      if (codes.length >= 4096) flush()
      continue
    }
    if (
      (need === 2 && cp < 0x80) ||
      (need === 3 && cp < 0x800) ||
      (need === 4 && cp < 0x10000) ||
      (cp >= 0xd800 && cp <= 0xdfff) ||
      cp > 0x10ffff
    ) {
      codes.push(0xfffd)
      i++
      if (codes.length >= 4096) flush()
      continue
    }
    i += need
    if (cp > 0xffff) {
      cp -= 0x10000
      codes.push(0xd800 + (cp >> 10), 0xdc00 + (cp & 0x3ff))
    } else {
      codes.push(cp)
    }
    if (codes.length >= 4096) flush()
  }
  flush()
  return parts.join('')
}

// Returns the offset where an incomplete trailing UTF-8 sequence starts, or
// bytes.length when the chunk ends on a character boundary. A chunk produced
// by an incremental UTF-8 encoder may end in a lead byte plus 0..2
// continuation bytes; that suffix belongs to the next chunk.
function incompleteTailStart(bytes) {
  var n = bytes.length
  if (n === 0) return 0
  var last = bytes[n - 1]
  if ((last & 0x80) === 0) return n
  var i = n - 1
  var cont = 0
  while (i >= 0 && (bytes[i] & 0xc0) === 0x80 && cont <= 3) {
    i--
    cont++
  }
  if (i < 0) return n
  var b = bytes[i]
  var need = 0
  if ((b & 0xe0) === 0xc0) need = 2
  else if ((b & 0xf0) === 0xe0) need = 3
  else if ((b & 0xf8) === 0xf0) need = 4
  else return n
  var have = n - i
  return have < need ? i : n
}

function looksLikeUtf8Chunk(bytes) {
  var n = bytes.length
  var start = 0
  // Leading continuation bytes may complete a character carried from the
  // previous chunk.
  while (start < n && start < 3 && (bytes[start] & 0xc0) === 0x80) start++
  var end = incompleteTailStart(bytes)
  var i = start
  while (i < end) {
    var b = bytes[i]
    if (b < 0x80) {
      i++
      continue
    }
    var need = 0
    var cp = 0
    if ((b & 0xe0) === 0xc0) {
      need = 2
      cp = b & 0x1f
    } else if ((b & 0xf0) === 0xe0) {
      need = 3
      cp = b & 0x0f
    } else if ((b & 0xf8) === 0xf0) {
      need = 4
      cp = b & 0x07
    } else {
      return false
    }
    if (i + need > end) return false
    for (var k = 1; k < need; k++) {
      var cb = bytes[i + k]
      if ((cb & 0xc0) !== 0x80) return false
      cp = (cp << 6) | (cb & 0x3f)
    }
    if (
      (need === 2 && cp < 0x80) ||
      (need === 3 && cp < 0x800) ||
      (need === 4 && cp < 0x10000) ||
      (cp >= 0xd800 && cp <= 0xdfff) ||
      cp > 0x10ffff
    ) {
      return false
    }
    i += need
  }
  return true
}

function parseNativeChunk(res) {
  if (typeof res === 'string') return { kind: 'text', text: res }
  if (!res || typeof res !== 'object') {
    throw utils.makeRpcError(-32000, 'Gateway returned an invalid http.chunk result')
  }
  var raw = res.data
  if (typeof raw !== 'string') {
    if (typeof res.body === 'string') raw = res.body
    else if (typeof res.chunk === 'string') raw = res.chunk
  }
  if (typeof raw !== 'string') {
    throw utils.makeRpcError(-32000, 'http.chunk returned no data')
  }
  var marker = typeof res.transfer === 'string' && res.chunks !== undefined && res.bytes !== undefined
  if (isBase64String(raw)) {
    var bytes = base64ToBytes(raw)
    if (bytes) {
      if (marker) return { kind: 'bytes', bytes: bytes }
      if (bytes.length <= NATIVE_CHUNK_RAW + 8 && looksLikeUtf8Chunk(bytes)) {
        return { kind: 'bytes', bytes: bytes }
      }
    }
  }
  return { kind: 'text', text: raw }
}

function createChunkBridge(rpcClient) {
  var transfers = Object.create(null)
  var order = []
  var timeoutMs = rpcMod.HTTP_RPC_TIMEOUT_MS

  function getState(transfer) {
    var st = transfers[transfer]
    if (!st) {
      st = {
        oneBased: true,
        seenSeq: false,
        tails: Object.create(null),
        tailPending: Object.create(null),
        inflight: Object.create(null),
      }
      transfers[transfer] = st
      order.push(transfer)
      if (order.length > MAX_TRANSFERS) {
        var old = order.shift()
        delete transfers[old]
      }
    }
    return st
  }

  function fetchRaw(transfer, st, nativeSeq, reqId) {
    var key = String(nativeSeq)
    if (st.inflight[key]) return st.inflight[key]
    var p = rpcClient.call('http.chunk', { transfer: transfer, seq: nativeSeq }, reqId, timeoutMs)
    st.inflight[key] = p
    var clear = function () {
      if (st.inflight[key] === p) delete st.inflight[key]
    }
    p.then(clear, clear)
    return p
  }

  function getPrevTail(transfer, st, nativeSeq) {
    if (nativeSeq <= 0) return Promise.resolve(EMPTY_BYTES)
    var index = nativeSeq - 1
    if (st.tails[index] !== undefined) return Promise.resolve(st.tails[index])
    if (st.tailPending[index]) return st.tailPending[index]
    var p = fetchRaw(transfer, st, index, undefined).then(function (res) {
      var parsed = parseNativeChunk(res)
      var tail = EMPTY_BYTES
      if (parsed.kind === 'bytes') {
        var start = incompleteTailStart(parsed.bytes)
        if (start < parsed.bytes.length) tail = parsed.bytes.slice(start)
      }
      st.tails[index] = tail
      delete st.tailPending[index]
      return tail
    })
    st.tailPending[index] = p
    var clear = function () {
      if (st.tailPending[index] === p) delete st.tailPending[index]
    }
    p.then(clear, clear)
    return p
  }

  function fetchPageChunk(params, reqId, locale) {
    if (!utils.isPlainObject(params)) {
      return Promise.reject(
        utils.makeRpcError(-32602, utils.t(locale, 'Invalid params: must be an object', '参数无效：必须是对象'), {
          field: 'params',
        }),
      )
    }
    var transfer = typeof params.transfer === 'string' ? params.transfer.trim() : ''
    if (!transfer) {
      return Promise.reject(
        utils.makeRpcError(-32602, utils.t(locale, 'transfer is required', '缺少 transfer 参数'), {
          field: 'transfer',
        }),
      )
    }
    var seq = params.seq
    if (typeof seq !== 'number' || !isFinite(seq) || Math.floor(seq) !== seq || seq < 0) {
      return Promise.reject(
        utils.makeRpcError(-32602, utils.t(locale, 'seq must be a non-negative integer', 'seq 必须是非负整数'), {
          field: 'seq',
        }),
      )
    }

    var st = getState(transfer)
    if (!st.seenSeq) {
      st.seenSeq = true
      // The page's first round numbers chunks from 1; a host that starts at
      // 0 (the page's fallback retry) is detected when seq 0 arrives.
      st.oneBased = seq !== 0
    } else if (seq === 0) {
      st.oneBased = false
    }
    var nativeSeq = st.oneBased ? seq - 1 : seq
    if (nativeSeq < 0) {
      return Promise.reject(
        utils.makeRpcError(-32602, utils.t(locale, 'Invalid chunk seq', '分片序号无效'), { field: 'seq' }),
      )
    }

    return Promise.all([
      fetchRaw(transfer, st, nativeSeq, reqId),
      getPrevTail(transfer, st, nativeSeq),
    ]).then(function (pair) {
      var raw = pair[0]
      var prevTail = pair[1]
      var parsed = parseNativeChunk(raw)
      var out = {
        transfer: raw && typeof raw === 'object' && typeof raw.transfer === 'string' ? raw.transfer : transfer,
        seq: seq,
      }
      if (raw && typeof raw === 'object') {
        if (raw.last !== undefined) out.last = !!raw.last
        if (raw.chunks !== undefined) out.chunks = raw.chunks
        if (raw.bytes !== undefined) out.bytes = raw.bytes
      }
      if (parsed.kind === 'text') {
        out.data = parsed.text
        return out
      }
      var bytes = parsed.bytes
      var ownTailStart = incompleteTailStart(bytes)
      if (ownTailStart < bytes.length) {
        st.tails[nativeSeq] = bytes.slice(ownTailStart)
      } else {
        st.tails[nativeSeq] = EMPTY_BYTES
      }
      delete st.tailPending[nativeSeq]
      var complete = ownTailStart > 0 ? bytes.subarray(0, ownTailStart) : EMPTY_BYTES
      var combined
      if (prevTail && prevTail.length > 0) {
        combined = new Uint8Array(prevTail.length + complete.length)
        combined.set(prevTail, 0)
        if (complete.length > 0) combined.set(complete, prevTail.length)
      } else {
        combined = complete
      }
      out.data = decodeUtf8Bytes(combined)
      return out
    })
  }

  // Reads a whole transfer (native 0-based seqs) as text; used for icons and
  // other internal chunked http.request calls.
  function readWholeText(meta, customTimeoutMs) {
    var transfer = meta && typeof meta.transfer === 'string' ? meta.transfer : ''
    var total = meta && typeof meta.chunks === 'number' ? meta.chunks : 0
    var ms = typeof customTimeoutMs === 'number' ? customTimeoutMs : timeoutMs
    if (!transfer || total <= 0) {
      return Promise.resolve({ text: '', bytes: EMPTY_BYTES })
    }
    var results = new Array(total)
    var cursor = 0
    function worker() {
      if (cursor >= total) return Promise.resolve()
      var idx = cursor++
      return rpcClient.call('http.chunk', { transfer: transfer, seq: idx }, undefined, ms).then(function (res) {
        results[idx] = parseNativeChunk(res)
        return worker()
      })
    }
    var workers = []
    var n = total < 4 ? total : 4
    for (var w = 0; w < n; w++) workers.push(worker())
    return Promise.all(workers).then(function () {
      var allBytes = true
      var i
      for (i = 0; i < total; i++) {
        if (!results[i] || results[i].kind !== 'bytes') {
          allBytes = false
          break
        }
      }
      if (allBytes) {
        var length = 0
        for (i = 0; i < total; i++) length += results[i].bytes.length
        var all = new Uint8Array(length)
        var offset = 0
        for (i = 0; i < total; i++) {
          all.set(results[i].bytes, offset)
          offset += results[i].bytes.length
        }
        return { text: decodeUtf8Bytes(all), bytes: all }
      }
      var text = ''
      for (i = 0; i < total; i++) {
        var item = results[i]
        if (!item) continue
        text += item.kind === 'bytes' ? decodeUtf8Bytes(item.bytes) : item.text
      }
      return { text: text, bytes: utf8Encode(text) }
    })
  }

  return {
    fetchPageChunk: fetchPageChunk,
    readWholeText: readWholeText,
  }
}

module.exports = {
  createChunkBridge: createChunkBridge,
  base64ToBytes: base64ToBytes,
  bytesToBase64: bytesToBase64,
  utf8Encode: utf8Encode,
  decodeUtf8Bytes: decodeUtf8Bytes,
  incompleteTailStart: incompleteTailStart,
  isBase64String: isBase64String,
}
  }

  __modules["./rpc-client"] = function (require, module, exports) {
'use strict'

var utils = require('./utils')

// Control-plane methods: exportInfo / uiState / icon / migration / status.
var DEFAULT_RPC_TIMEOUT_MS = 45000
// http.request and http.chunk may wait on an upstream call; the page itself
// gives up at 60 s, so Tier 2 allows the native bridge more headroom.
var HTTP_RPC_TIMEOUT_MS = 120000
// Count serialized UTF-8 bytes, using the same conservative 1 MB budget
// as the custom page and the native stdout writer.
var MAX_NATIVE_FRAME_BYTES = 1000000

function createRpcClient(kettuApi, options) {
  var opts = options || {}
  var timeoutMs = typeof opts.timeoutMs === 'number' ? opts.timeoutMs : DEFAULT_RPC_TIMEOUT_MS
  var onEvent = typeof opts.onEvent === 'function' ? opts.onEvent : function () {}
  var onExit = typeof opts.onExit === 'function' ? opts.onExit : function () {}

  var seq = 1
  var running = false
  var startingPromise = null
  var pending = Object.create(null)

  // Page IDs repeat across frames and reloads. Only native IDs go on the wire.
  function cancel(id, error) {
    var entry = pending[id]
    if (!entry) return
    delete pending[id]
    clearTimeout(entry.timer)
    entry.reject(error || utils.makeRpcError(-32000, 'Request cancelled'))
    if (entry.sent) {
      kettuApi.call('native.send', { jsonrpc: '2.0', method: 'cancel', params: { id: id } }).catch(function () {})
    }
  }

  function rejectAllPending(code, message, data) {
    var keys = Object.keys(pending)
    for (var i = 0; i < keys.length; i++) {
      var id = keys[i]
      var entry = pending[id]
      delete pending[id]
      if (entry) {
        clearTimeout(entry.timer)
        entry.reject(utils.makeRpcError(code, message, data))
      }
    }
  }

  function ensureStarted() {
    if (running) return Promise.resolve()
    if (startingPromise) return startingPromise
    startingPromise = Promise.resolve()
      .then(function () {
        return kettuApi.call('native.start')
      })
      .then(function () {
        running = true
        startingPromise = null
      })
      .catch(function (err) {
        running = false
        startingPromise = null
        throw utils.normalizeError(err, -32000)
      })
    return startingPromise
  }

  // A native.send that failed because the program stopped running between
  // our start check and the send: forget the running flag and start it once
  // more for this call (Kettu's `ended`/`stopped` can call native.start
  // again; a program kept `down` after three crashes answers with the
  // keep-down error and the caller still gets a clean -32000).
  function sendFrame(method, frame, id) {
    function attempt(retried) {
      return Promise.resolve()
        .then(function () {
          if (!pending[id]) return
          pending[id].sent = true
          return kettuApi.call('native.send', frame)
        })
        .catch(function (err) {
          if (!retried && pending[id]) {
            running = false
            startingPromise = null
            return ensureStarted().then(function () {
              return attempt(true)
            })
          }
          throw err
        })
    }
    return attempt(false).catch(function (err) {
      if (pending[id]) {
        clearTimeout(pending[id].timer)
        delete pending[id]
      }
      var msg = err && err.message ? String(err.message) : String(err || 'native.send failed')
      if (!utils.isRpcLikeError(err)) {
        throw utils.makeRpcError(-32000, 'Native program unavailable: ' + msg, { method: method })
      }
      throw utils.normalizeError(err, -32000)
    })
  }

  function call(method, params, pageCall, callTimeoutMs) {
    var limit = typeof callTimeoutMs === 'number' ? callTimeoutMs : timeoutMs
    return ensureStarted().then(function () {
      return new Promise(function (resolve, reject) {
        var id = 'r-' + seq++
        if (pageCall && typeof pageCall === 'object') {
          if (pageCall.cancelled) return reject(utils.makeRpcError(-32000, 'Request cancelled'))
          pageCall.cancel = function () { cancel(id) }
        }
        var frame = {
          jsonrpc: '2.0',
          id: id,
          method: method,
          params: params !== undefined && params !== null ? params : {},
        }
        var encoded
        try {
          encoded = JSON.stringify(frame)
        } catch (err) {
          reject(
            utils.makeRpcError(-32602, 'Invalid RPC params: ' + (err && err.message ? err.message : String(err)), {
              method: method,
            }),
          )
          return
        }
        if (utils.utf8ByteLength(encoded) > MAX_NATIVE_FRAME_BYTES) {
          reject(
            utils.makeRpcError(-32602, 'Request exceeds the 1 MB message limit', {
              method: method,
              limit: MAX_NATIVE_FRAME_BYTES,
            }),
          )
          return
        }
        var timer = setTimeout(function () {
          cancel(id, utils.makeRpcError(-32000, 'Gateway RPC timeout for ' + method, {
            method: method, timeoutMs: limit,
          }))
        }, limit)

        pending[id] = {
          resolve: resolve,
          reject: reject,
          timer: timer,
          method: method,
        }

        sendFrame(method, frame, id).catch(function (err) {
          reject(err)
        })
      })
    })
  }

  function handleNativeMessage(payload) {
    var msg = payload && typeof payload === 'object' ? payload.message : null
    if (!msg || typeof msg !== 'object') return

    // JSON-RPC response (has id)
    if (msg.id !== undefined && msg.id !== null) {
      var key = String(msg.id)
      var entry = pending[key]
      if (!entry) return
      delete pending[key]
      clearTimeout(entry.timer)
      if (msg.error && typeof msg.error === 'object') {
        entry.reject(
          utils.makeRpcError(
            typeof msg.error.code === 'number' ? msg.error.code : -32000,
            msg.error.message || 'Gateway error',
            msg.error.data,
          ),
        )
      } else {
        entry.resolve(msg.result)
      }
      return
    }

    // JSON-RPC notification (no id, has method)
    if (typeof msg.method === 'string') {
      onEvent(msg.method, msg.params)
    }
  }

  function handleNativeExited(payload) {
    var info = payload && typeof payload === 'object' ? payload : {}
    var outcome = info.outcome || 'ended'
    running = outcome === 'restarting'
    startingPromise = null
    rejectAllPending(-32000, 'Gateway exited (' + outcome + ')', {
      outcome: outcome,
      exitCode: info.exitCode !== undefined ? info.exitCode : null,
      signal: info.signal !== undefined ? info.signal : null,
    })
    onExit(info)
  }

  function isRunning() {
    return running
  }

  function setRunning(val) {
    running = !!val
  }

  function pendingCount() {
    return Object.keys(pending).length
  }

  return {
    ensureStarted: ensureStarted,
    call: call,
    handleNativeMessage: handleNativeMessage,
    handleNativeExited: handleNativeExited,
    isRunning: isRunning,
    setRunning: setRunning,
    pendingCount: pendingCount,
  }
}

module.exports = {
  createRpcClient: createRpcClient,
  DEFAULT_RPC_TIMEOUT_MS: DEFAULT_RPC_TIMEOUT_MS,
  HTTP_RPC_TIMEOUT_MS: HTTP_RPC_TIMEOUT_MS,
  MAX_NATIVE_FRAME_BYTES: MAX_NATIVE_FRAME_BYTES,
}
  }

  __modules["./event-queue"] = function (require, module, exports) {
'use strict'

// Forward native event notifications to the page: coalesce by event name
// (newer replaces older), flush at most one event per 100 ms slot (<= 10/s)
// with the same priority order as the Go bridge emitter.
var EVENT_GAP_MS = 100
var EVENT_PRIORITY = ['migration.done', 'plugin.install', 'state', 'usage']

function hasOwn(obj, key) {
  return Object.prototype.hasOwnProperty.call(obj, key)
}

function createEventQueue(broadcast, options) {
  var opts = options || {}
  var gap = typeof opts.gapMs === 'number' ? opts.gapMs : EVENT_GAP_MS
  var pending = Object.create(null)
  var timer = null
  var lastFlushAt = -1e12

  function hasPending() {
    for (var k in pending) {
      if (hasOwn(pending, k)) return true
    }
    return false
  }

  function pick() {
    for (var i = 0; i < EVENT_PRIORITY.length; i++) {
      var name = EVENT_PRIORITY[i]
      if (hasOwn(pending, name)) return name
    }
    var keys = Object.keys(pending)
    return keys.length > 0 ? keys[0] : ''
  }

  function schedule() {
    if (timer) return
    var wait = gap - (Date.now() - lastFlushAt)
    if (wait <= 0) {
      flush()
      return
    }
    timer = setTimeout(function () {
      timer = null
      flush()
    }, wait < 1 ? 1 : wait)
  }

  function flush() {
    timer = null
    var name = pick()
    if (!name) return
    var data = pending[name]
    delete pending[name]
    lastFlushAt = Date.now()
    try {
      broadcast(name, data)
    } catch (e) {
      /* page delivery is best effort */
    }
    if (hasPending()) schedule()
  }

  function enqueue(name, data) {
    if (!name) return
    pending[name] = data
    schedule()
  }

  function clear() {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    pending = Object.create(null)
  }

  return {
    enqueue: enqueue,
    clear: clear,
    pendingCount: function () {
      return Object.keys(pending).length
    },
  }
}

module.exports = {
  createEventQueue: createEventQueue,
  EVENT_GAP_MS: EVENT_GAP_MS,
  EVENT_PRIORITY: EVENT_PRIORITY,
}
  }

  __modules["./bridge"] = function (require, module, exports) {
'use strict'

var utils = require('./utils')
var chunkMod = require('./chunk')
var rpcMod = require('./rpc-client')

var ICON_TIMEOUT_MS = 15000
var MAX_ICON_DATA_URL = 512 * 1024
var MAX_ICON_CACHE = 64
var MAX_ICON_CACHE_BYTES = 4 * 1024 * 1024
// Tier 3 (0.3.0): the native folder picker and save/open dialogs may stay
// open for minutes; the Go bridge caps a dialog at five minutes and answers
// canceled when the caller's context goes away.
var NATIVE_DIALOG_TIMEOUT_MS = 310000

var MIME_BY_EXT = {
  svg: 'image/svg+xml',
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  webp: 'image/webp',
  ico: 'image/x-icon',
}

function hasOwn(obj, key) {
  return Object.prototype.hasOwnProperty.call(obj, key)
}

function ensureParams(params, locale) {
  if (params === undefined || params === null) return {}
  if (!utils.isPlainObject(params)) {
    throw utils.makeRpcError(-32602, utils.t(locale, 'Invalid params: must be an object', '参数无效：必须是对象'), {
      field: 'params',
    })
  }
  return params
}

function callWithFallback(rpcClient, methods, params, reqId) {
  var index = 0
  function attempt() {
    var method = methods[index++]
    return rpcClient.call(method, params, reqId).catch(function (err) {
      if (err && err.code === -32601 && index < methods.length) {
        return attempt()
      }
      throw err
    })
  }
  return attempt()
}

function adaptUiStateGet(res, params) {
  if (typeof params.key === 'string' && params.key) {
    var single = { key: params.key, value: null }
    if (res && typeof res === 'object') {
      if (hasOwn(res, 'value')) single.value = res.value
      else if (res.state && typeof res.state === 'object' && hasOwn(res.state, params.key)) {
        single.value = res.state[params.key]
      }
      if (res.updatedAt !== undefined) single.updatedAt = res.updatedAt
    }
    return single
  }
  var values = {}
  var updatedAt
  if (res && typeof res === 'object') {
    var src = null
    if (res.values && typeof res.values === 'object' && !Array.isArray(res.values)) {
      src = res.values
    } else if (res.state && typeof res.state === 'object' && !Array.isArray(res.state)) {
      src = res.state
    }
    if (src) {
      var keys = Object.keys(src)
      for (var i = 0; i < keys.length; i++) values[keys[i]] = src[keys[i]]
    }
    updatedAt = res.updatedAt
  }
  var out = { values: values }
  if (updatedAt !== undefined) out.updatedAt = updatedAt
  return out
}

function normalizeLoopbackKey(res) {
  if (typeof res === 'string') return { key: res, loopbackKey: res }
  if (res && typeof res === 'object') {
    var out = utils.copyOwn({}, res)
    var key = ''
    if (typeof out.key === 'string' && out.key) key = out.key
    else if (typeof out.loopbackKey === 'string' && out.loopbackKey) key = out.loopbackKey
    if (key) {
      out.key = key
      out.loopbackKey = key
    }
    return out
  }
  return { key: '', loopbackKey: '' }
}

function contentTypeOf(headers) {
  if (!headers || typeof headers !== 'object') return ''
  var keys = Object.keys(headers)
  for (var i = 0; i < keys.length; i++) {
    if (keys[i].toLowerCase() === 'content-type') {
      var raw = headers[keys[i]]
      if (typeof raw !== 'string') return ''
      var semi = raw.indexOf(';')
      return (semi >= 0 ? raw.slice(0, semi) : raw).trim().toLowerCase()
    }
  }
  return ''
}

function mimeFromPath(path) {
  var clean = String(path || '').split('?')[0].split('#')[0]
  var dot = clean.lastIndexOf('.')
  if (dot < 0) return ''
  var ext = clean.slice(dot + 1).toLowerCase()
  return MIME_BY_EXT[ext] || ''
}

function isSafeIconFile(name) {
  if (typeof name !== 'string' || !name || name.length > 120) return false
  if (name.indexOf('..') >= 0) return false
  return /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(name)
}

function iconPathForName(name, locale) {
  var raw = typeof name === 'string' ? name.trim() : ''
  if (
    !raw ||
    raw.indexOf('\\') >= 0 ||
    raw.indexOf('..') >= 0 ||
    raw.indexOf('?') >= 0 ||
    raw.indexOf('#') >= 0 ||
    /[\u0000-\u001f\u007f]/.test(raw)
  ) {
    throw utils.makeRpcError(-32602, utils.t(locale, 'Invalid icon name', '无效的图标名称'), { field: 'name' })
  }
  if (raw.indexOf('api/icons/') === 0) {
    var stored = raw.slice('api/icons/'.length)
    if (!stored || stored.length > 200 || stored.indexOf('/') >= 0) {
      throw utils.makeRpcError(-32602, utils.t(locale, 'Invalid icon name', '无效的图标名称'), { field: 'name' })
    }
    return '/api/icons/' + stored
  }
  if (raw.indexOf('icons/') === 0) raw = raw.slice('icons/'.length)
  if (!isSafeIconFile(raw)) {
    throw utils.makeRpcError(-32602, utils.t(locale, 'Invalid icon name', '无效的图标名称'), { field: 'name' })
  }
  return '/icons/' + encodeURIComponent(raw)
}

function isRemoteIconUrl(value) {
  return (
    value.indexOf('http://') === 0 || value.indexOf('https://') === 0 || value.indexOf('data:image/') === 0
  )
}

function createBridgeAdapter(rpcClient, chunkBridge) {
  var iconCache = Object.create(null)
  var iconOrder = []
  var iconCacheBytes = 0

  function putIconCache(path, result) {
    if (iconCache[path]) {
      iconCacheBytes -= iconCache[path].dataUrl.length
    } else {
      iconOrder.push(path)
    }
    iconCache[path] = result
    iconCacheBytes += result.dataUrl.length
    while (iconOrder.length > MAX_ICON_CACHE || iconCacheBytes > MAX_ICON_CACHE_BYTES) {
      var oldest = iconOrder.shift()
      var dropped = iconCache[oldest]
      if (dropped) {
        iconCacheBytes -= dropped.dataUrl.length
        delete iconCache[oldest]
      }
    }
  }

  function requestHttp(params, reqId, locale) {
    var p = ensureParams(params, locale)
    return rpcClient.call('http.request', p, reqId, p.path === '/api/plugins/choose' ? NATIVE_DIALOG_TIMEOUT_MS : rpcMod.HTTP_RPC_TIMEOUT_MS)
  }

  function requestChunk(params, reqId, locale) {
    return chunkBridge.fetchPageChunk(params, reqId, locale)
  }

  function exportInfo(params, reqId, locale) {
    var p = ensureParams(params, locale)
    return callWithFallback(rpcClient, ['bridge.exportInfo', 'kettu.exportInfo'], p, reqId)
  }

  function loopbackKey(params, reqId, locale) {
    var p = ensureParams(params, locale)
    return rpcClient
      .call('bridge.loopbackKey', p, reqId)
      .catch(function (err) {
        if (err && err.code === -32601) {
          return callWithFallback(rpcClient, ['bridge.exportInfo', 'kettu.exportInfo'], {
            protocol: 'anthropic',
          }).then(function (info) {
            var key = info && typeof info.loopbackKey === 'string' ? info.loopbackKey : ''
            return normalizeLoopbackKey({ key: key, loopbackKey: key })
          })
        }
        throw err
      })
      .then(normalizeLoopbackKey)
  }

  function uiStateGet(params, reqId, locale) {
    var p = ensureParams(params, locale)
    return rpcClient.call('bridge.uiState.get', p, reqId).then(function (res) {
      return adaptUiStateGet(res, p)
    })
  }

  function uiStateSet(params, reqId, locale) {
    var p = ensureParams(params, locale)
    var q = {}
    if (typeof p.key === 'string' && p.key) {
      q.key = p.key
      q.value = p.value === undefined ? null : p.value
    } else if (hasOwn(p, 'state')) {
      q.state = p.state
    } else {
      q = p
    }
    return rpcClient.call('bridge.uiState.set', q, reqId).then(function (res) {
      var out = utils.copyOwn({}, res)
      var ok = !(res && res.ok === false)
      out.ok = ok
      out.saved = ok
      return out
    })
  }

  function migration(params, reqId, locale) {
    var p = ensureParams(params, locale)
    return rpcClient.call('bridge.migration', p, reqId).then(function (res) {
      var out = utils.copyOwn({}, res)
      var report = res && res.report ? res.report : null
      if (!out.values || typeof out.values !== 'object') out.values = {}
      if (report) {
        if (out.migrated === undefined) out.migrated = !!report.migrated
        if (out.ok === undefined) out.ok = report.ok !== false
      } else if (out.migrated === undefined) {
        out.migrated = false
      }
      return out
    })
  }

  function callNativeIcon(url, params) {
    var q = { url: url }
    if (params && params.mask) q.mask = true
    return rpcClient.call('bridge.icon', q, undefined, ICON_TIMEOUT_MS).then(function (res) {
      if (typeof res === 'string') return { ok: true, url: res, dataUrl: res }
      if (res && typeof res === 'object') {
        var dataUrl =
          typeof res.dataUrl === 'string' && res.dataUrl
            ? res.dataUrl
            : typeof res.url === 'string'
              ? res.url
              : ''
        if (dataUrl && res.ok !== false) {
          var okOut = utils.copyOwn({}, res)
          okOut.ok = true
          okOut.url = dataUrl
          okOut.dataUrl = dataUrl
          if (okOut.sourceUrl === undefined) okOut.sourceUrl = url
          return okOut
        }
        var failOut = utils.copyOwn({}, res)
        failOut.ok = false
        if (!failOut.detail) failOut.detail = 'icon not found'
        return failOut
      }
      return { ok: false, detail: 'icon not found' }
    })
  }

  function fetchIconByPath(path, locale) {
    if (iconCache[path]) return Promise.resolve(utils.copyOwn({}, iconCache[path]))
    return rpcClient
      .call('http.request', { method: 'GET', path: path }, undefined, ICON_TIMEOUT_MS)
      .then(function (res) {
        if (!res || typeof res !== 'object') {
          throw utils.makeRpcError(-32000, 'Gateway returned an invalid icon response')
        }
        if (res.chunked) {
          return chunkBridge.readWholeText(res, ICON_TIMEOUT_MS).then(function (full) {
            return { status: 200, headers: {}, body: full.text, bytes: full.bytes }
          })
        }
        return res
      })
      .then(function (res) {
        var status = typeof res.status === 'number' ? res.status : 200
        if (status < 200 || status >= 300) {
          return {
            ok: false,
            detail: utils.t(locale, 'Icon not found (HTTP ' + status + ')', '图标不存在（HTTP ' + status + '）'),
          }
        }
        var mime = contentTypeOf(res.headers) || mimeFromPath(path)
        if (!mime || mime.indexOf('image/') !== 0) {
          return {
            ok: false,
            detail: utils.t(locale, 'Icon response is not an image', '图标响应不是图片'),
          }
        }
        var encoded
        if (typeof res.bodyBase64 === 'string' && res.bodyBase64.length > 0) {
          // Binary icons arrive base64-encoded from the Go bridge.
          if (!chunkMod.isBase64String(res.bodyBase64)) {
            return {
              ok: false,
              detail: utils.t(locale, 'Icon response has invalid base64', '图标响应的 base64 无效'),
            }
          }
          encoded = res.bodyBase64
        } else if (res.bytes && typeof res.bytes.length === 'number') {
          encoded = chunkMod.bytesToBase64(res.bytes)
        } else {
          var body =
            typeof res.body === 'string' ? res.body : res.body === undefined || res.body === null ? '' : String(res.body)
          if (mime !== 'image/svg+xml' && body.indexOf('\ufffd') >= 0) {
            return {
              ok: false,
              detail: utils.t(
                locale,
                'Binary icon is not readable through http.request',
                'http.request 无法读取二进制图标',
              ),
            }
          }
          encoded = chunkMod.bytesToBase64(chunkMod.utf8Encode(body))
        }
        var dataUrl = 'data:' + mime + ';base64,' + encoded
        if (dataUrl.length > MAX_ICON_DATA_URL) {
          return {
            ok: false,
            detail: utils.t(locale, 'Icon exceeds 512 KiB', '图标超过 512 KiB'),
          }
        }
        var result = { ok: true, url: dataUrl, dataUrl: dataUrl, sourceUrl: path }
        putIconCache(path, result)
        return utils.copyOwn({}, result)
      })
  }

  function icon(params, reqId, locale) {
    var p = ensureParams(params, locale)
    var url = typeof p.url === 'string' ? p.url.trim() : ''
    if (url) {
      if (!isRemoteIconUrl(url)) {
        return Promise.reject(
          utils.makeRpcError(
            -32602,
            utils.t(locale, 'Icon url must be http(s) or data:image/', '图标 url 必须是 http(s) 或 data:image/'),
            { field: 'url' },
          ),
        )
      }
      return callNativeIcon(url, p)
    }
    var name = typeof p.name === 'string' ? p.name.trim() : ''
    if (!name) {
      return Promise.reject(
        utils.makeRpcError(-32602, utils.t(locale, 'Icon name or url is required', '缺少图标 name 或 url 参数'), {
          field: 'name',
        }),
      )
    }
    if (isRemoteIconUrl(name)) {
      return callNativeIcon(name, p)
    }
    var path
    try {
      path = iconPathForName(name, locale)
    } catch (err) {
      return Promise.reject(err)
    }
    return fetchIconByPath(path, locale)
  }

  // Tier 3 native calls (0.3.0): forwarded to the Go bridge. Dialog calls
  // (chooseFolder / saveDialog / openDialog) can wait for the user; their
  // timeout is five minutes plus slack (the Go side caps the dialog at five
  // minutes and answers canceled when the caller goes away).
  function nativeDialog(name, params, reqId, locale) {
    var p = ensureParams(params, locale)
    return rpcClient.call('bridge.' + name, p, reqId, name === 'saveExport' || name === 'saveWords' ? 375000 : NATIVE_DIALOG_TIMEOUT_MS)
  }
  function nativeControl(method, params, reqId, locale) {
    var p = ensureParams(params, locale)
    return rpcClient.call(method, p, reqId)
  }

  return {
    requestHttp: requestHttp,
    requestChunk: requestChunk,
    exportInfo: exportInfo,
    loopbackKey: loopbackKey,
    uiStateGet: uiStateGet,
    uiStateSet: uiStateSet,
    migration: migration,
    icon: icon,
    nativeDialog: nativeDialog,
    nativeControl: nativeControl,
  }
}

module.exports = {
  createBridgeAdapter: createBridgeAdapter,
  adaptUiStateGet: adaptUiStateGet,
  normalizeLoopbackKey: normalizeLoopbackKey,
  iconPathForName: iconPathForName,
  ICON_TIMEOUT_MS: ICON_TIMEOUT_MS,
  MAX_ICON_DATA_URL: MAX_ICON_DATA_URL,
  NATIVE_DIALOG_TIMEOUT_MS: NATIVE_DIALOG_TIMEOUT_MS,
}
  }

  __modules["./host-bridge"] = function (require, module, exports) {
'use strict'

var utils = require('./utils')

var ALLOWED_PROTOCOLS = {
  anthropic: true,
  chat: true,
  responses: true,
  gemini: true,
}

function createHostBridge(kettuApi, rpcClient, getLocale) {
  var registeredIds = Object.create(null)
  var lastSyncedProtocols = Object.create(null)

  function importProvidersDraft() {
    return kettuApi.call('providers.list').then(function (list) {
      var providers = Array.isArray(list) ? list : []
      var drafts = []
      for (var i = 0; i < providers.length; i++) {
        var p = providers[i]
        if (!p || utils.isOwnPluginProvider(p)) continue
        var protocols = {}
        if (p.endpoints && typeof p.endpoints === 'object') {
          var epKeys = Object.keys(p.endpoints)
          for (var j = 0; j < epKeys.length; j++) {
            var k = epKeys[j]
            if (ALLOWED_PROTOCOLS[k] && typeof p.endpoints[k] === 'string' && p.endpoints[k]) {
              protocols[k] = p.endpoints[k]
            }
          }
        }
        var models = Array.isArray(p.models)
          ? p.models.filter(function (m) {
              return typeof m === 'string' && m.length > 0
            })
          : []
        drafts.push({
          name: typeof p.name === 'string' && p.name ? p.name : String(p.id || 'Provider'),
          presetId: p.presetId !== undefined ? p.presetId : null,
          isLocal: !!p.isLocal,
          protocols: protocols,
          models: models,
          authType: 'api_key',
        })
      }
      return { drafts: drafts }
    })
  }

  function exportInfo(protocol, call) {
    var params = { protocol: protocol }
    return rpcClient.call('bridge.exportInfo', params, call).catch(function (err) {
      if (err && err.code === -32601) {
        return rpcClient.call('kettu.exportInfo', params, call)
      }
      throw err
    })
  }

  function syncRegisteredProvider(params, options) {
    var opts = options || {}
    var silent = !!opts.silent
    var locale = opts.locale || getLocale()
    var protocol =
      params && typeof params.protocol === 'string' && ALLOWED_PROTOCOLS[params.protocol]
        ? params.protocol
        : 'anthropic'

    function checkActive() {
      if (opts.call && opts.call.cancelled) throw utils.makeRpcError(-32000, 'Request cancelled')
    }
    return exportInfo(protocol, opts.call).catch(function (err) {
      // Queue saturation also uses -32001; only the export guard marks a listener outage.
      if (silent && opts.call && err && err.code === -32001 && err.data && err.data.listenerDown === true) {
        opts.call.listenerDown = true
      }
      throw err
    }).then(function (info) {
      checkActive()
      if (!info || !info.provider) {
        throw utils.makeRpcError(-32000, utils.t(locale, 'Gateway returned empty exportInfo', '网关返回的导出信息为空'))
      }
      var provider = info.provider
      var loopbackKey = typeof info.loopbackKey === 'string' ? info.loopbackKey : ''

      return Promise.all([
        kettuApi.call('settings.secret', 'loopbackKey'),
        kettuApi.call('settings.get', 'gatewayOrigin'),
      ]).then(function (pair) {
        checkActive()
        var savedSecret = pair[0]
        var savedOrigin = pair[1]

        // 1. Check loopbackKey secret
        if (!savedSecret || (loopbackKey && savedSecret !== loopbackKey)) {
          if (silent) {
            return {
              synced: false,
              needsLoopbackKey: true,
              copiedKey: false,
              protocol: protocol,
              providerId: provider.id,
            }
          }
          var copyPromise = loopbackKey
            ? kettuApi.call('system.clipboard.write', loopbackKey).then(function () { return true }, function () { return false })
            : Promise.resolve(false)
          return copyPromise.then(function (copied) {
            checkActive()
            var notice = copied ? utils.t(
              locale,
              'Loopback key copied. Paste it into Plugin Settings -> Loopback Gateway Key to finish syncing.',
              '已复制本机回环密钥，请前往插件设置「本机回环密钥」粘贴保存以完成同步。',
            ) : utils.t(locale, 'Could not copy the loopback key. Check clipboard access and retry.', '未能复制本机回环密钥，请检查剪贴板权限后重试。')
            return kettuApi
              .call('ui.toast', notice, copied ? 'info' : 'warning')
              .catch(function () {
                return null
              })
              .then(function () {
                checkActive()
                if (copied) lastSyncedProtocols[protocol] = true
                return {
                  synced: false,
                  needsLoopbackKey: true,
                  copiedKey: copied,
                  protocol: protocol,
                  providerId: provider.id,
                  message: notice,
                }
              })
          })
        }

        // 2. Check gatewayOrigin matches provider.baseUrl
        var expectedOrigin = utils.normalizeOrigin(provider.baseUrl)
        var actualOrigin = utils.normalizeOrigin(savedOrigin)
        if (!actualOrigin || (expectedOrigin && actualOrigin !== expectedOrigin)) {
          var originMsg = utils.t(
            locale,
            'Set Plugin Settings -> Gateway Origin to ' + provider.baseUrl + ' before syncing.',
            '请先在插件设置「网关监听地址」中填入 ' + provider.baseUrl + ' 后再同步。',
          )
          if (silent) {
            return {
              synced: false,
              needsGatewayOrigin: true,
              expectedOrigin: provider.baseUrl,
              currentOrigin: typeof savedOrigin === 'string' ? savedOrigin : '',
              protocol: protocol,
              providerId: provider.id,
            }
          }
          return kettuApi
            .call('ui.toast', originMsg, 'warning')
            .then(function () { return true }, function () { return false })
            .then(function (notified) {
              checkActive()
              if (notified) lastSyncedProtocols[protocol] = true
              return {
                synced: false,
                needsGatewayOrigin: true,
                expectedOrigin: provider.baseUrl,
                currentOrigin: typeof savedOrigin === 'string' ? savedOrigin : '',
                protocol: protocol,
                providerId: provider.id,
                message: originMsg,
              }
            })
        }

        // 3. Ensure at least one model is present (host rejects empty models list)
        var models = Array.isArray(provider.models) ? provider.models.slice(0, 500) : []
        if (models.length === 0) {
          var emptyMsg = utils.t(
            locale,
            'No models available to register. Add an upstream or route group first.',
            '当前没有可注册的模型，请先添加上游服务商或路由组。',
          )
          if (!silent) {
            kettuApi.call('ui.toast', emptyMsg, 'warning').catch(function () {})
          }
          return {
            synced: false,
            noModels: true,
            protocol: protocol,
            providerId: provider.id,
            message: emptyMsg,
          }
        }

        var registration = {
          id: provider.id,
          name: provider.name || 'Kettu Gateway',
          protocol: provider.protocol || protocol,
          baseUrl: provider.baseUrl,
          models: models,
          keySetting: provider.keySetting || 'loopbackKey',
          auth: provider.auth || 'bearer',
        }

        var doRegister = function () {
          checkActive()
          return kettuApi.call('providers.register', registration).then(function (res) {
            checkActive()
            registeredIds[registration.id] = true
            lastSyncedProtocols[protocol] = true
            return {
              synced: true,
              updated: false,
              provider: res && res.provider ? res.provider : registration.id,
              providerId: registration.id,
              protocol: protocol,
              modelCount: models.length,
            }
          })
        }

        var promise
        if (registeredIds[registration.id]) {
          promise = kettuApi
            .call('providers.update', registration)
            .then(function (res) {
              checkActive()
              lastSyncedProtocols[protocol] = true
              return {
                synced: true,
                updated: true,
                provider: res && res.provider ? res.provider : registration.id,
                providerId: registration.id,
                protocol: protocol,
                modelCount: models.length,
              }
            })
            .catch(function () {
              return doRegister()
            })
        } else {
          promise = doRegister()
        }

        return promise.then(function (out) {
          checkActive()
          if (!silent) {
            var okMsg = utils.t(
              locale,
              'Synced Kettu provider (' + out.modelCount + ' models).',
              '已同步 Kettu 模型服务商（共 ' + out.modelCount + ' 个模型）。',
            )
            kettuApi.call('ui.toast', okMsg, 'success').catch(function () {})
          }
          return out
        })
      })
    })
  }

  function autoSyncIfEnabled(locale, call) {
    return kettuApi
      .call('settings.get', 'autoSyncProvider')
      .then(function (enabled) {
        if (enabled === false || call.cancelled) return false
        var protocols = Object.keys(lastSyncedProtocols)
        if (protocols.length === 0) protocols = ['anthropic']
        var chain = Promise.resolve()
        for (var i = 0; i < protocols.length; i++) {
          ;(function (proto) {
            chain = chain.then(function () {
              if (call.cancelled || call.listenerDown) return
              return syncRegisteredProvider({ protocol: proto }, { silent: true, locale: locale, call: call }).catch(function () {})
            })
          })(protocols[i])
        }
        return chain.then(function () { return !!call.listenerDown })
      })
      .catch(function () { return false })
  }

  function openExternal(params, locale) {
    var loc = locale || getLocale()
    var url = params && typeof params.url === 'string' ? params.url.trim() : ''
    var mode = params && params.mode === 'copy' ? 'copy' : 'open'
    if (!url) {
      return Promise.reject(utils.makeRpcError(-32602, utils.t(loc, 'url is required', '缺少 url 参数'), { field: 'url' }))
    }

    if (mode === 'copy') {
      return kettuApi.call('system.clipboard.write', url).then(function () {
        return { opened: false, copied: true }
      })
    }

    var scheme = utils.getScheme(url)
    if (scheme === 'kettu') {
      return kettuApi.call('system.clipboard.write', url).then(function () {
        var msg = utils.t(
          loc,
          'Import link copied. Paste it in Kettu -> Add Provider to import.',
          '已复制导入链接，请到 Kettu「添加供应商」粘贴导入。',
        )
        return kettuApi
          .call('ui.toast', msg, 'info')
          .catch(function () {
            return null
          })
          .then(function () {
            return { opened: false, copied: true, reason: 'scheme_not_openable' }
          })
      })
    }

    if (scheme !== 'http' && scheme !== 'https' && scheme !== 'mailto') {
      return kettuApi.call('system.clipboard.write', url).then(function () {
        return { opened: false, copied: true, reason: 'scheme_not_openable' }
      })
    }

    return kettuApi
      .call('system.open', url)
      .then(function () {
        return { opened: true, copied: false }
      })
      .catch(function (err) {
        return kettuApi
          .call('system.clipboard.write', url)
          .then(function () {
            return {
              opened: false,
              copied: true,
              reason: err && err.message ? err.message : 'open_failed',
            }
          })
      })
  }

  return {
    importProvidersDraft: importProvidersDraft,
    syncRegisteredProvider: syncRegisteredProvider,
    autoSyncIfEnabled: autoSyncIfEnabled,
    openExternal: openExternal,
  }
}

module.exports = {
  createHostBridge: createHostBridge,
}
  }

  __modules["./views"] = function (require, module, exports) {
'use strict'

var utils = require('./utils')

function buildStatusView(state, locale) {
  var running = !!(state && state.running)
  var baseUrl = state && state.baseUrl ? state.baseUrl : 'http://127.0.0.1:18425'
  var modelCount =
    state && typeof state.modelCount === 'number'
      ? state.modelCount
      : state && Array.isArray(state.models)
        ? state.models.length
        : 0
  var lanText =
    state && state.lanEnabled
      ? Array.isArray(state.lanUrls) && state.lanUrls.length > 0
        ? state.lanUrls.join(', ')
        : Array.isArray(state.lanAddresses) && state.lanAddresses.length > 0
          ? state.lanAddresses
              .map(function (addr) {
                return 'http://' + addr + ':' + (state.port || 18425)
              })
              .join(', ')
          : utils.t(locale, 'Enabled', '已开启')
      : utils.t(locale, 'Localhost only (127.0.0.1)', '仅本机（127.0.0.1）')

  var fields = [
    {
      label: utils.t(locale, 'Status', '运行状态'),
      value: running ? utils.t(locale, 'Running', '运行中') : utils.t(locale, 'Stopped', '已停止'),
    },
    {
      label: utils.t(locale, 'Local Endpoint', '本机地址'),
      value: baseUrl,
      mono: true,
    },
    {
      label: utils.t(locale, 'Exposed Models', '对外模型数'),
      value: String(modelCount),
    },
    {
      label: utils.t(locale, 'LAN Access', '局域网访问'),
      value: lanText,
      mono: !!(state && state.lanEnabled),
    },
  ]

  if (state && typeof state.version === 'string' && state.version) {
    fields.push({
      label: utils.t(locale, 'Gateway Version', '网关版本'),
      value: state.version,
      mono: true,
    })
  }

  if (state && typeof state.activeRequests === 'number') {
    fields.push({
      label: utils.t(locale, 'Active Requests', '活跃请求'),
      value: String(state.activeRequests),
    })
  }

  return {
    title: utils.t(locale, 'Kettu Gateway', 'Kettu 网关'),
    subtitle: running
      ? utils.t(
          locale,
          'Local multi-provider gateway is active.',
          '本机多上游 Kettu 网关正在运行。',
        )
      : utils.t(
          locale,
          'Gateway is currently stopped. Use the buttons below or open the management panel to start it.',
          '网关当前未运行，可使用下方按钮或打开管理面板启动。',
        ),
    icon: 'globe',
    badges: [
      {
        text: running ? utils.t(locale, 'Running', '运行中') : utils.t(locale, 'Stopped', '已停止'),
        tone: running ? 'success' : 'warning',
      },
    ],
    fields: fields,
  }
}

module.exports = {
  buildStatusView: buildStatusView,
}
  }

  __modules["./index"] = function (require, module, exports) {
'use strict'

var utils = require('./utils')
var rpcMod = require('./rpc-client')
var hostMod = require('./host-bridge')
var viewsMod = require('./views')
var chunkMod = require('./chunk')
var bridgeMod = require('./bridge')
var eventQueueMod = require('./event-queue')

var MAX_PAGE_MESSAGE_BYTES = rpcMod.MAX_NATIVE_FRAME_BYTES

// Native event notifications (Go bridge contract v1) mapped to page events.
var EVENT_MAP = {
  'event.state': 'state',
  'event.gateway.state': 'state',
  'event.usage': 'usage',
  'event.plugin.install': 'plugin.install',
  'event.migration.done': 'migration.done',
}

// Page method -> native JSON-RPC method. Aliases are accepted so both the
// new page names (kettu.exportInfo / bridge.exportInfo) and the bare names
// used by bridge envelopes keep working.
var FORWARDED_METHODS = {
  'http.request': 'http.request',
  'http.chunk': 'http.chunk',
  'bridge.exportInfo': 'bridge.exportInfo',
  'kettu.exportInfo': 'bridge.exportInfo',
  exportInfo: 'bridge.exportInfo',
  'bridge.loopbackKey': 'bridge.loopbackKey',
  'kettu.loopbackKey': 'bridge.loopbackKey',
  loopbackKey: 'bridge.loopbackKey',
  'bridge.uiState.get': 'bridge.uiState.get',
  'uiState.get': 'bridge.uiState.get',
  'bridge.uiState.set': 'bridge.uiState.set',
  'uiState.set': 'bridge.uiState.set',
  'bridge.icon': 'bridge.icon',
  icon: 'bridge.icon',
  'bridge.migration': 'bridge.migration',
  migration: 'bridge.migration',
  'gateway.status': 'gateway.status',
  // Tier 3 native host capabilities (0.3.0): forwarded to the Go bridge as
  // bridge.<name>. The kettu.* names are what the console's runtime calls;
  // the bridge.* names let a page send a bridge envelope too.
  'kettu.chooseFolder': 'bridge.chooseFolder',
  'bridge.chooseFolder': 'bridge.chooseFolder',
  chooseFolder: 'bridge.chooseFolder',
  'kettu.saveDialog': 'bridge.saveDialog',
  'bridge.saveDialog': 'bridge.saveDialog',
  saveDialog: 'bridge.saveDialog',
  'kettu.openDialog': 'bridge.openDialog',
  'bridge.openDialog': 'bridge.openDialog',
  openDialog: 'bridge.openDialog',
  'kettu.saveExport': 'bridge.saveExport',
  'kettu.saveWords': 'bridge.saveWords',
  'kettu.saveFile': 'bridge.saveFile',
  'bridge.saveFile': 'bridge.saveFile',
  saveFile: 'bridge.saveFile',
  'kettu.readFile': 'bridge.readFile',
  'bridge.readFile': 'bridge.readFile',
  readFile: 'bridge.readFile',
  'kettu.openPath': 'bridge.openPath',
  'bridge.openPath': 'bridge.openPath',
  openPath: 'bridge.openPath',
  'kettu.lan': 'bridge.lan',
  'bridge.lan': 'bridge.lan',
  lan: 'bridge.lan',
  'kettu.capabilities': 'bridge.capabilities',
  'bridge.capabilities': 'bridge.capabilities',
  capabilities: 'bridge.capabilities',
}

var LOCAL_METHODS = {
  'kettu.importProvidersDraft': 'importProvidersDraft',
  importProvidersDraft: 'importProvidersDraft',
  'kettu.syncRegisteredProvider': 'syncRegisteredProvider',
  syncRegisteredProvider: 'syncRegisteredProvider',
  'kettu.openExternal': 'openExternal',
  openExternal: 'openExternal',
}

function init(kettuApi) {
  var currentLocale = 'en'
  // Panels share this badge. An earlier read must not roll back a later reply or event.
  var statusSeq = 0, appliedStatus = 0
  var statusRetry = null, syncOnRecovery = false, activeSync = null, recoverySyncState = null
  function clearStatusRetry() {
    if (statusRetry !== null) clearTimeout(statusRetry)
    statusRetry = null
  }

  // The host outlives panels. Do not discard a pending check merely because
  // another read started: that panel can disappear before its reply.
  function scheduleStatusRetry() {
    if (statusRetry !== null) return
    statusRetry = setTimeout(function () {
      statusRetry = null
      if (rpcClient.isRunning()) refreshGatewayStatus(true)
    }, 600)
  }
  var latestState = {
    running: false,
    port: 18425,
    baseUrl: 'http://127.0.0.1:18425',
    lanEnabled: false,
    lanAddresses: [],
    lanUrls: [],
    modelCount: 0,
    models: [],
  }

  function getLocale() {
    return currentLocale
  }

  function updateSidebarBadge(value) {
    return kettuApi.call('ui.setBadge', 'gateway-home', value).catch(function () {
      return null
    })
  }

  function updateStatusBar() {
    var line = utils.formatStatusLine(latestState, currentLocale)
    return kettuApi.call('status.set', line).catch(function () {
      return null
    })
  }

  function messageBytes(message) {
    try {
      return utils.utf8ByteLength(JSON.stringify(message))
    } catch (e) {
      return -1
    }
  }

  function sendPageMessage(target, message) {
    var bytes = messageBytes(message)
    if (bytes < 0 || bytes > MAX_PAGE_MESSAGE_BYTES) return Promise.resolve(0)
    return kettuApi.call('ui.postMessage', message, target).catch(function () {
      return 0
    })
  }

  function broadcastToConsole(message) {
    return sendPageMessage({ view: 'console' }, message)
  }

  function broadcastEvent(name, data) {
    return broadcastToConsole({
      type: 'event',
      event: name,
      data: data !== undefined ? data : null,
    })
  }

  function refreshDeclarativeViews() {
    return kettuApi.call('views.refresh', {}).catch(function () {
      return null
    })
  }

  var eventQueue = eventQueueMod.createEventQueue(function (name, data) {
    broadcastEvent(name, data)
  })

  var hostBridge = null

  var rpcClient = rpcMod.createRpcClient(kettuApi, {
    onEvent: function (method, params) {
      if (method === 'event.state' || method === 'event.gateway.state') {
        if (params && typeof params === 'object') {
          clearStatusRetry()
          // The watcher may report the same recovery after a status read did.
          var alreadySyncingRecovery = recoverySyncState && !syncOnRecovery &&
            stateFingerprint(recoverySyncState) === stateFingerprint(params)
          recoverySyncState = null
          appliedStatus = ++statusSeq
          latestState = params
          rpcClient.setRunning(true) // The native control plane survives listener failures.
          updateStatusBar()
          updateSidebarBadge(params.running ? null : true)
          refreshDeclarativeViews()
          if (!params.running) cancelAutoSync()
          else if (hostBridge && !alreadySyncingRecovery) autoSync(false)
        }
      }
      var uiEvent = EVENT_MAP[method]
      if (!uiEvent) return
      eventQueue.enqueue(uiEvent, params !== undefined ? params : null)
    },
    onExit: function (info) {
      var outcome = info && info.outcome ? info.outcome : 'ended'
      clearStatusRetry()
      appliedStatus = ++statusSeq
      cancelAutoSync()
      syncOnRecovery = false
      latestState = {
        running: false,
        port: latestState && latestState.port ? latestState.port : 18425,
        baseUrl: latestState && latestState.baseUrl ? latestState.baseUrl : 'http://127.0.0.1:18425',
        lanEnabled: !!(latestState && latestState.lanEnabled),
        lanAddresses: latestState && Array.isArray(latestState.lanAddresses) ? latestState.lanAddresses : [],
        lanUrls: latestState && Array.isArray(latestState.lanUrls) ? latestState.lanUrls : [],
        modelCount: latestState && typeof latestState.modelCount === 'number' ? latestState.modelCount : 0,
        models: latestState && Array.isArray(latestState.models) ? latestState.models : [],
        exitOutcome: outcome,
      }
      updateStatusBar()
      updateSidebarBadge(outcome === 'restarting' ? null : true)
      refreshDeclarativeViews()
      eventQueue.enqueue('state', latestState)
    },
  })

  var chunkBridge = chunkMod.createChunkBridge(rpcClient)
  var bridgeApi = bridgeMod.createBridgeAdapter(rpcClient, chunkBridge)
  hostBridge = hostMod.createHostBridge(kettuApi, rpcClient, getLocale)

  function stateFingerprint(state) {
    return JSON.stringify(state, function (key, value) { return key === 'uptimeSec' ? undefined : value })
  }

  function cancelAutoSync() {
    recoverySyncState = null
    if (!activeSync) return
    activeSync.cancelled = true
    if (activeSync.cancel) activeSync.cancel()
    activeSync = null
  }

  function autoSync(recovery) {
    cancelAutoSync()
    syncOnRecovery = !latestState.running
    if (syncOnRecovery) return
    if (recovery) recoverySyncState = latestState
    var call = activeSync = {}
    hostBridge.autoSyncIfEnabled(currentLocale, call).then(function (listenerDown) {
      if (activeSync !== call) return
      activeSync = null
      if (!listenerDown) return
      // Reads dispatched before the outage cannot spend the recovery attempt.
      appliedStatus = ++statusSeq
      syncOnRecovery = true
      // A second outage keeps the intent for the next real status change,
      // but must never start a status/export polling loop.
      if (!recovery) scheduleStatusRetry()
    })
  }

  function readGatewayStatus(params, call, recheck) {
    var seq = ++statusSeq
    return rpcClient.call('gateway.status', params || {}, call).then(function (st) {
      // An unanswered read cannot replace a snapshot; its panel may close.
      if (seq < appliedStatus || (call && call.cancelled)) return latestState
      if (st && typeof st.running === 'boolean') {
        var recovered = appliedStatus > 0 && !latestState.running && st.running
        appliedStatus = seq
        latestState = st
        updateStatusBar()
        updateSidebarBadge(st.running ? null : true)
        if (!st.running) {
          if (activeSync) syncOnRecovery = true
          cancelAutoSync()
          if (!recheck) scheduleStatusRetry()
        } else {
          clearStatusRetry()
          if (recovered) {
            refreshDeclarativeViews()
            eventQueue.enqueue('state', st)
          }
          if (syncOnRecovery) autoSync(true)
        }
      }
      return call && statusRetry !== null ? utils.copyOwn({ hostRecheck: true }, latestState) : latestState
    })
  }

  function refreshGatewayStatus(recheck) {
    return readGatewayStatus(null, null, recheck).catch(function () { return latestState })
  }

  function dispatchRpc(method, params, reqId, locale) {
    var local = LOCAL_METHODS[method]
    if (local === 'importProvidersDraft') {
      return hostBridge.importProvidersDraft()
    }
    if (local === 'syncRegisteredProvider') {
      return hostBridge.syncRegisteredProvider(params || {}, { silent: false, locale: locale, call: reqId })
    }
    if (local === 'openExternal') {
      return hostBridge.openExternal(params || {}, locale)
    }

    var nativeMethod = FORWARDED_METHODS[method]
    if (!nativeMethod) {
      return Promise.reject(
        utils.makeRpcError(-32601, utils.t(locale, 'Unknown RPC method: ' + method, '未知的 RPC 方法：' + method), {
          method: method,
        }),
      )
    }
    if (nativeMethod === 'http.request') return bridgeApi.requestHttp(params, reqId, locale)
    if (nativeMethod === 'http.chunk') return bridgeApi.requestChunk(params, reqId, locale)
    if (nativeMethod === 'bridge.exportInfo') return bridgeApi.exportInfo(params, reqId, locale)
    if (nativeMethod === 'bridge.loopbackKey') return bridgeApi.loopbackKey(params, reqId, locale)
    if (nativeMethod === 'bridge.uiState.get') return bridgeApi.uiStateGet(params, reqId, locale)
    if (nativeMethod === 'bridge.uiState.set') return bridgeApi.uiStateSet(params, reqId, locale)
    if (nativeMethod === 'bridge.icon') return bridgeApi.icon(params, reqId, locale)
    if (nativeMethod === 'bridge.migration') return bridgeApi.migration(params, reqId, locale)
    // Tier 3 native calls: the picker and dialogs may stay open for minutes
    // (the page's own timeout is longer too); everything else uses the
    // default control-plane timeout. Params must be an object.
    if (nativeMethod === 'bridge.saveWords' || nativeMethod === 'bridge.saveExport' || nativeMethod === 'bridge.chooseFolder' || nativeMethod === 'bridge.saveDialog' || nativeMethod === 'bridge.openDialog') {
      return bridgeApi.nativeDialog(nativeMethod.slice('bridge.'.length), params, reqId, locale)
    }
    if (
      nativeMethod === 'bridge.saveFile' ||
      nativeMethod === 'bridge.readFile' ||
      nativeMethod === 'bridge.openPath' ||
      nativeMethod === 'bridge.lan' ||
      nativeMethod === 'bridge.capabilities'
    ) {
      return bridgeApi.nativeControl(nativeMethod, params, reqId, locale)
    }
    if (nativeMethod === 'gateway.status') return readGatewayStatus(params, reqId)
    return Promise.reject(
      utils.makeRpcError(-32601, utils.t(locale, 'Unknown RPC method: ' + method, '未知的 RPC 方法：' + method), {
        method: method,
      }),
    )
  }

  function deliverReply(target, replyType, message) {
    var bytes = messageBytes(message)
    if (bytes < 0 || bytes > MAX_PAGE_MESSAGE_BYTES) {
      var errorData = { limit: MAX_PAGE_MESSAGE_BYTES }
      if (bytes >= 0) errorData.bytes = bytes
      message = {
        type: replyType,
        reqId: message && message.reqId !== undefined ? message.reqId : '',
        ok: false,
        error: utils.makeRpcError(-32000, 'Response exceeds the 1 MB message limit', errorData),
      }
    }
    return kettuApi.call('ui.postMessage', message, target).catch(function () {
      // The host can also refuse a burst. Don't replay the operation or
      // include the rejected payload / host exception in a log or reply.
      return kettuApi.call('ui.postMessage', {
        type: replyType,
        reqId: message.reqId,
        ok: false,
        error: utils.makeRpcError(-32000, 'Kettu rejected the gateway reply'),
      }, target).catch(function () {
        console.warn('[kettu-gateway] Could not deliver page reply')
        return 0
      })
    })
  }

  // Register listeners synchronously on load
  kettuApi.on('native.message', function (payload) {
    rpcClient.handleNativeMessage(payload)
  })

  kettuApi.on('native.exited', function (payload) {
    rpcClient.handleNativeExited(payload)
  })

  kettuApi.on('app.locale', function (payload) {
    if (payload && typeof payload.locale === 'string') {
      currentLocale = payload.locale
      updateStatusBar()
    }
  })

  kettuApi.on('settings.changed', function (payload) {
    if (!payload || typeof payload !== 'object') return
    if (payload.key === 'loopbackKey') {
      broadcastToConsole({
        type: 'event',
        event: 'host.settings',
        data: {
          key: payload.key,
          secret: !!payload.secret,
          value: payload.secret ? null : payload.value,
        },
      })
    } else if (payload.key === 'autoSyncProvider' && payload.value === false) {
      cancelAutoSync()
      syncOnRecovery = false
      return
    } else if (payload.key !== 'gatewayOrigin' && payload.key !== 'autoSyncProvider') return
    if (!rpcClient.isRunning()) return
    // Keep only the intent, never a setting value. Recovery reads the latest settings.
    if (!syncOnRecovery || statusRetry === null) autoSync(false)
  })

  kettuApi.on('background.wake', function () {
    return refreshGatewayStatus()
  })

  var pageCalls = new Map()
  kettuApi.on('ui.message', function (payload) {
    if (!payload || typeof payload !== 'object') return
    var msg = payload.message
    if (!msg || typeof msg !== 'object') return
    var key = JSON.stringify([payload.frame || payload.view || 'console', msg.reqId])
    if (msg.type === 'cancel') {
      var active = pageCalls.get(key)
      if (active) {
        active.cancelled = true
        if (active.cancel) active.cancel()
      }
      return
    }
    var envelope = msg.type === 'bridge' ? 'bridge' : msg.type === 'rpc' ? 'rpc' : ''
    if (!envelope) return

    var reqId = typeof msg.reqId === 'string' ? msg.reqId : ''
    var method = typeof msg.method === 'string' ? msg.method : ''
    var frame = payload.frame
    var locale = typeof payload.locale === 'string' && payload.locale ? payload.locale : currentLocale
    var target = frame ? { frame: frame } : { view: payload.view || 'console' }
    var replyType = envelope === 'bridge' ? 'bridge.result' : 'rpc.result'

    var call = {}
    pageCalls.set(key, call)
    // Kettu's custom-view host (PluginFrames.say) delivers a page's messages
    // strictly one at a time and waits for this listener's returned promise
    // before it passes the next one. Never return the RPC promise here: the
    // page matches replies by reqId, so answer asynchronously through
    // ui.postMessage and let the next click through at once. One slow gateway
    // API call must not stall every later button of the console.
    Promise.resolve()
      .then(function () {
        if (!method) {
          throw utils.makeRpcError(-32600, utils.t(locale, 'Missing RPC method', '缺少 RPC 方法名'))
        }
        if (!call.cancelled) return dispatchRpc(method, msg.params, call, locale)
      })
      .then(function (result) {
        if (call.cancelled || pageCalls.get(key) !== call) return
        return deliverReply(target, replyType, {
          type: replyType,
          reqId: reqId,
          ok: true,
          result: result !== undefined ? result : null,
        })
      })
      .catch(function (err) {
        if (call.cancelled || pageCalls.get(key) !== call) return
        return deliverReply(target, replyType, {
          type: replyType,
          reqId: reqId,
          ok: false,
          error: utils.normalizeError(err, -32000),
        })
      })
      .finally(function () { if (pageCalls.get(key) === call) pageCalls.delete(key) })
    return undefined
  })

  kettuApi.on('view.data', function (req) {
    var locale = req && typeof req.locale === 'string' && req.locale ? req.locale : currentLocale

    return refreshGatewayStatus().then(function (st) {
      return viewsMod.buildStatusView(st, locale)
    })
  })

  kettuApi.on('action.run', function (req) {
    var locale = req && typeof req.locale === 'string' && req.locale ? req.locale : currentLocale
    var actionId = req && req.action ? req.action : ''

    if (actionId === 'open-console') {
      return { open: { view: 'console' } }
    }

    if (actionId === 'sync-provider') {
      return hostBridge
        .syncRegisteredProvider({ protocol: 'anthropic' }, { silent: false, locale: locale })
        .then(function (res) {
          if (res && res.synced) {
            return {
              notice: utils.t(
                locale,
                'Synced Kettu provider (' + res.modelCount + ' models).',
                '已同步 Kettu 服务商（' + res.modelCount + ' 个模型）。',
              ),
            }
          }
          return res && res.message ? { notice: res.message } : undefined
        })
        .catch(function (err) {
          return { error: err && err.message ? err.message : String(err) }
        })
    }

    if (actionId === 'copy-gateway-url') {
      return refreshGatewayStatus()
        .then(function (st) {
          var url = st && st.baseUrl ? st.baseUrl : 'http://127.0.0.1:18425'
          return kettuApi.call('system.clipboard.write', url).then(function () {
            return {
              notice: utils.t(locale, 'Copied gateway URL: ' + url, '已复制网关地址：' + url),
            }
          })
        })
        .catch(function (err) {
          return { error: err && err.message ? err.message : String(err) }
        })
    }

    return undefined
  })

  // Initial bootstrap: read locale, then start gateway lazily
  kettuApi
    .call('app.locale')
    .then(function (loc) {
      if (typeof loc === 'string' && loc) currentLocale = loc
    })
    .catch(function () {})
    .then(function () {
      return refreshGatewayStatus()
    })
}

if (typeof kettu !== 'undefined') {
  init(kettu)
}

module.exports = {
  init: init,
  FORWARDED_METHODS: FORWARDED_METHODS,
  EVENT_MAP: EVENT_MAP,
  LOCAL_METHODS: LOCAL_METHODS,
  DEFAULT_RPC_TIMEOUT_MS: rpcMod.DEFAULT_RPC_TIMEOUT_MS,
  HTTP_RPC_TIMEOUT_MS: rpcMod.HTTP_RPC_TIMEOUT_MS,
  MAX_PAGE_MESSAGE_BYTES: MAX_PAGE_MESSAGE_BYTES,
}
  }

  var entry = __require("./index")
  if (typeof module !== "undefined" && module && module.exports) {
    module.exports = entry
  }
})()

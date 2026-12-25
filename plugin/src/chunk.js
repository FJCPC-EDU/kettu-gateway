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

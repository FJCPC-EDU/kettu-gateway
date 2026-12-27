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

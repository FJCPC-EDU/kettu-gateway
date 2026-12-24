'use strict'

var utils = require('./utils')

var DEFAULT_RPC_TIMEOUT_MS = 30000

function createRpcClient(kettuApi, options) {
  var opts = options || {}
  var timeoutMs = typeof opts.timeoutMs === 'number' ? opts.timeoutMs : DEFAULT_RPC_TIMEOUT_MS
  var onEvent = typeof opts.onEvent === 'function' ? opts.onEvent : function () {}
  var onExit = typeof opts.onExit === 'function' ? opts.onExit : function () {}

  var seq = 1
  var running = false
  var startingPromise = null
  var pending = Object.create(null)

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
        throw err
      })
    return startingPromise
  }

  function call(method, params, reqId) {
    var id = typeof reqId === 'string' && reqId.length > 0 ? reqId : 'r-' + seq++
    return ensureStarted().then(function () {
      return new Promise(function (resolve, reject) {
        if (pending[id]) {
          id = id + '-' + seq++
        }
        var timer = setTimeout(function () {
          if (pending[id]) {
            delete pending[id]
            reject(utils.makeRpcError(-32000, 'Gateway RPC timeout for ' + method, { method: method, timeoutMs: timeoutMs }))
          }
        }, timeoutMs)

        pending[id] = {
          resolve: resolve,
          reject: reject,
          timer: timer,
          method: method,
        }

        var frame = {
          jsonrpc: '2.0',
          id: id,
          method: method,
          params: params !== undefined && params !== null ? params : {},
        }

        Promise.resolve()
          .then(function () {
            return kettuApi.call('native.send', frame)
          })
          .catch(function (err) {
            if (pending[id]) {
              clearTimeout(pending[id].timer)
              delete pending[id]
            }
            reject(utils.normalizeError(err, -32000))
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
}

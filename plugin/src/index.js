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
  var statusRetry = null, syncOnRecovery = false
  function nextStatus() {
    if (statusRetry !== null) clearTimeout(statusRetry)
    statusRetry = null
    return ++statusSeq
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
          appliedStatus = nextStatus()
          latestState = params
          rpcClient.setRunning(true) // The native control plane survives listener failures.
          updateStatusBar()
          updateSidebarBadge(params.running ? null : true)
          refreshDeclarativeViews()
          if (hostBridge && params.running) {
            syncOnRecovery = false
            hostBridge.autoSyncIfEnabled(currentLocale)
          }
        }
      }
      var uiEvent = EVENT_MAP[method]
      if (!uiEvent) return
      eventQueue.enqueue(uiEvent, params !== undefined ? params : null)
    },
    onExit: function (info) {
      var outcome = info && info.outcome ? info.outcome : 'ended'
      appliedStatus = nextStatus()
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

  function readGatewayStatus(params, call, recheck) {
    var seq = nextStatus()
    return rpcClient.call('gateway.status', params || {}, call).then(function (st) {
      if (seq < appliedStatus || (recheck && seq !== statusSeq) || (call && call.cancelled)) return latestState
      if (st && typeof st.running === 'boolean') {
        appliedStatus = seq
        latestState = st
        updateStatusBar()
        updateSidebarBadge(st.running ? null : true)
        // A same-address restart can fit between two 500 ms samples. The
        // custom page owns its own retry; host reads share just one timer.
        if (!st.running && !call && !recheck && seq === statusSeq) {
          statusRetry = setTimeout(function () {
            statusRetry = null
            if (seq === statusSeq && rpcClient.isRunning()) refreshGatewayStatus(true)
          }, 600)
        }
        if (st.running && recheck) refreshDeclarativeViews()
        if (st.running && syncOnRecovery) {
          syncOnRecovery = false
          hostBridge.autoSyncIfEnabled(currentLocale)
        }
      }
      return latestState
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
      syncOnRecovery = false
      return
    } else if (payload.key !== 'gatewayOrigin' && payload.key !== 'autoSyncProvider') return
    if (!rpcClient.isRunning()) return
    // Keep only the intent, never a setting value. Recovery reads the latest settings.
    syncOnRecovery = !latestState.running
    if (!syncOnRecovery) hostBridge.autoSyncIfEnabled(currentLocale)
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

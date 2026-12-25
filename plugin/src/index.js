'use strict'

var utils = require('./utils')
var rpcMod = require('./rpc-client')
var hostMod = require('./host-bridge')
var viewsMod = require('./views')

var GATEWAY_EVENT_MAP = {
  'event.gateway.state': 'gateway.state',
  'event.log.entry': 'log.entry',
  'event.oauth.completed': 'oauth.completed',
}

var FORWARDED_METHODS = {
  'gateway.status': true,
  'gateway.updateServer': true,
  'upstreams.list': true,
  'upstreams.presets': true,
  'upstreams.save': true,
  'upstreams.delete': true,
  'upstreams.test': true,
  'upstreams.fetchModels': true,
  'upstreams.fetchIcon': true,
  'oauth.start': true,
  'oauth.poll': true,
  'oauth.status': true,
  'oauth.cancel': true,
  'oauth.discoverLocal': true,
  'groups.list': true,
  'groups.save': true,
  'groups.delete': true,
  'keys.list': true,
  'keys.create': true,
  'keys.update': true,
  'keys.revoke': true,
  'logs.recent': true,
  'stats.summary': true,
  'kettu.exportInfo': true,
}

function init(kettuApi) {
  var currentLocale = 'en'
  var latestState = {
    running: false,
    port: 18425,
    baseUrl: 'http://127.0.0.1:18425',
    lanEnabled: false,
    lanAddresses: [],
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

  function broadcastToConsole(message) {
    return kettuApi.call('ui.postMessage', message, { view: 'console' }).catch(function () {
      return 0
    })
  }

  function refreshDeclarativeViews() {
    return kettuApi.call('views.refresh', {}).catch(function () {
      return null
    })
  }

  var hostBridge = null

  var rpcClient = rpcMod.createRpcClient(kettuApi, {
    onEvent: function (method, params) {
      var uiEvent = GATEWAY_EVENT_MAP[method]
      if (!uiEvent) return

      if (method === 'event.gateway.state' && params && typeof params === 'object') {
        latestState = params
        rpcClient.setRunning(!!params.running)
        updateStatusBar()
        updateSidebarBadge(null)
        refreshDeclarativeViews()
        if (hostBridge && params.running) {
          hostBridge.autoSyncIfEnabled(currentLocale)
        }
      }

      broadcastToConsole({
        type: 'event',
        event: uiEvent,
        data: params !== undefined ? params : null,
      })
    },
    onExit: function (info) {
      var outcome = info && info.outcome ? info.outcome : 'ended'
      latestState = {
        running: false,
        port: latestState && latestState.port ? latestState.port : 18425,
        baseUrl: latestState && latestState.baseUrl ? latestState.baseUrl : 'http://127.0.0.1:18425',
        lanEnabled: !!(latestState && latestState.lanEnabled),
        lanAddresses: latestState && Array.isArray(latestState.lanAddresses) ? latestState.lanAddresses : [],
        modelCount: latestState && typeof latestState.modelCount === 'number' ? latestState.modelCount : 0,
        models: latestState && Array.isArray(latestState.models) ? latestState.models : [],
        exitOutcome: outcome,
      }
      updateStatusBar()
      updateSidebarBadge(outcome === 'restarting' ? null : true)
      refreshDeclarativeViews()
      broadcastToConsole({
        type: 'event',
        event: 'gateway.state',
        data: latestState,
      })
    },
  })

  hostBridge = hostMod.createHostBridge(kettuApi, rpcClient, getLocale)

  function refreshGatewayStatus() {
    return rpcClient
      .call('gateway.status', {})
      .then(function (st) {
        if (st && typeof st === 'object') {
          latestState = st
          updateStatusBar()
          updateSidebarBadge(st.running ? null : true)
        }
        return latestState
      })
      .catch(function () {
        return latestState
      })
  }

  function dispatchRpc(method, params, reqId, locale) {
    if (method === 'kettu.importProvidersDraft') {
      return hostBridge.importProvidersDraft()
    }
    if (method === 'kettu.syncRegisteredProvider') {
      return hostBridge.syncRegisteredProvider(params || {}, { silent: false, locale: locale })
    }
    if (method === 'kettu.openExternal') {
      return hostBridge.openExternal(params || {}, locale)
    }
    if (FORWARDED_METHODS[method]) {
      return rpcClient.call(method, params !== undefined ? params : {}, reqId).then(function (res) {
        if ((method === 'gateway.status' || method === 'gateway.updateServer') && res && typeof res === 'object') {
          latestState = res
          updateStatusBar()
        }
        return res
      })
    }
    return Promise.reject(
      utils.makeRpcError(-32601, utils.t(locale, 'Unknown RPC method: ' + method, '未知的 RPC 方法：' + method), {
        method: method,
      }),
    )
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
    if (payload.key === 'loopbackKey' || payload.key === 'gatewayOrigin') {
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
      }
      if (rpcClient.isRunning()) {
        hostBridge.autoSyncIfEnabled(currentLocale)
      }
    }
  })

  kettuApi.on('background.wake', function () {
    return refreshGatewayStatus()
  })

  kettuApi.on('ui.message', function (payload) {
    if (!payload || typeof payload !== 'object') return
    var msg = payload.message
    if (!msg || typeof msg !== 'object' || msg.type !== 'rpc') return

    var reqId = typeof msg.reqId === 'string' ? msg.reqId : ''
    var method = typeof msg.method === 'string' ? msg.method : ''
    var frame = payload.frame
    var locale = typeof payload.locale === 'string' && payload.locale ? payload.locale : currentLocale
    var target = frame ? { frame: frame } : { view: payload.view || 'console' }

    return Promise.resolve()
      .then(function () {
        if (!method) {
          throw utils.makeRpcError(-32600, utils.t(locale, 'Missing RPC method', '缺少 RPC 方法名'))
        }
        return dispatchRpc(method, msg.params, reqId, locale)
      })
      .then(function (result) {
        return kettuApi.call(
          'ui.postMessage',
          {
            type: 'rpc.result',
            reqId: reqId,
            ok: true,
            result: result !== undefined ? result : null,
          },
          target,
        )
      })
      .catch(function (err) {
        return kettuApi.call(
          'ui.postMessage',
          {
            type: 'rpc.result',
            reqId: reqId,
            ok: false,
            error: utils.normalizeError(err, -32000),
          },
          target,
        )
      })
  })

  kettuApi.on('view.data', function (req) {
    var locale = req && typeof req.locale === 'string' && req.locale ? req.locale : currentLocale
    var viewId = req && req.view ? req.view : 'status'
    var isPage = viewId === 'status'

    return refreshGatewayStatus().then(function (st) {
      return viewsMod.buildStatusView(st, locale, isPage)
    })
  })

  kettuApi.on('view.action', function (req) {
    var locale = req && typeof req.locale === 'string' && req.locale ? req.locale : currentLocale
    var actionId = req && req.action ? req.action : ''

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

    if (actionId === 'copy-url') {
      var url = latestState && latestState.baseUrl ? latestState.baseUrl : 'http://127.0.0.1:18425'
      return kettuApi
        .call('system.clipboard.write', url)
        .then(function () {
          return {
            notice: utils.t(locale, 'Copied gateway URL: ' + url, '已复制网关地址：' + url),
          }
        })
        .catch(function (err) {
          return { error: err && err.message ? err.message : String(err) }
        })
    }

    if (actionId === 'refresh') {
      return refreshGatewayStatus().then(function () {
        return {
          notice: utils.t(locale, 'Gateway status refreshed.', '已刷新网关状态。'),
        }
      })
    }

    return undefined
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
}

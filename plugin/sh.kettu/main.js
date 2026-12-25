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

function normalizeError(err, fallbackCode) {
  if (err && typeof err === 'object' && typeof err.code === 'number' && typeof err.message === 'string') {
    return makeRpcError(err.code, err.message, err.data)
  }
  var msg = err && typeof err.message === 'string' ? err.message : String(err || 'Unknown error')
  return makeRpcError(typeof fallbackCode === 'number' ? fallbackCode : -32000, msg)
}

module.exports = {
  isZh: isZh,
  t: t,
  normalizeOrigin: normalizeOrigin,
  getScheme: getScheme,
  isOwnPluginProvider: isOwnPluginProvider,
  formatStatusLine: formatStatusLine,
  makeRpcError: makeRpcError,
  normalizeError: normalizeError,
}
  }

  __modules["./rpc-client"] = function (require, module, exports) {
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

  function syncRegisteredProvider(params, options) {
    var opts = options || {}
    var silent = !!opts.silent
    var locale = opts.locale || getLocale()
    var protocol =
      params && typeof params.protocol === 'string' && ALLOWED_PROTOCOLS[params.protocol]
        ? params.protocol
        : 'anthropic'

    return rpcClient.call('kettu.exportInfo', { protocol: protocol }).then(function (info) {
      if (!info || !info.provider) {
        throw utils.makeRpcError(-32000, utils.t(locale, 'Gateway returned empty exportInfo', '网关返回的导出信息为空'))
      }
      var provider = info.provider
      var loopbackKey = typeof info.loopbackKey === 'string' ? info.loopbackKey : ''

      return Promise.all([
        kettuApi.call('settings.secret', 'loopbackKey'),
        kettuApi.call('settings.get', 'gatewayOrigin'),
      ]).then(function (pair) {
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
            ? kettuApi.call('system.clipboard.write', loopbackKey).catch(function () {
                return null
              })
            : Promise.resolve(null)

          return copyPromise.then(function () {
            var notice = utils.t(
              locale,
              'Loopback key copied. Paste it into Plugin Settings -> Loopback Gateway Key to finish syncing.',
              '已复制本机回环密钥，请前往插件设置「本机回环密钥」粘贴保存以完成同步。',
            )
            return kettuApi
              .call('ui.toast', notice, 'info')
              .catch(function () {
                return null
              })
              .then(function () {
                return {
                  synced: false,
                  needsLoopbackKey: true,
                  copiedKey: !!loopbackKey,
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
            .catch(function () {
              return null
            })
            .then(function () {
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
          return kettuApi.call('providers.register', registration).then(function (res) {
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

  function autoSyncIfEnabled(locale) {
    return kettuApi
      .call('settings.get', 'autoSyncProvider')
      .then(function (enabled) {
        if (enabled === false) return null
        var protocols = Object.keys(lastSyncedProtocols)
        if (protocols.length === 0) protocols = ['anthropic']
        var chain = Promise.resolve()
        for (var i = 0; i < protocols.length; i++) {
          ;(function (proto) {
            chain = chain.then(function () {
              return syncRegisteredProvider({ protocol: proto }, { silent: true, locale: locale }).catch(
                function () {
                  return null
                },
              )
            })
          })(protocols[i])
        }
        return chain
      })
      .catch(function () {
        return null
      })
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

function buildStatusView(state, locale, isPage) {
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
      ? Array.isArray(state.lanAddresses) && state.lanAddresses.length > 0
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

  var actions = []
  if (isPage) {
    actions.push({
      id: 'open-console',
      label: utils.t(locale, 'Open Management Panel', '打开管理面板'),
      icon: 'globe',
      primary: true,
      open: { view: 'console' },
    })
  }
  actions.push({
    id: 'sync-provider',
    label: utils.t(locale, 'Sync Kettu Provider', '同步 Kettu 服务商'),
    icon: 'reload',
    primary: !isPage,
  })
  actions.push({
    id: 'copy-url',
    label: utils.t(locale, 'Copy Gateway URL', '复制网关地址'),
    icon: 'link',
  })
  actions.push({
    id: 'refresh',
    label: utils.t(locale, 'Refresh', '刷新状态'),
    icon: 'reload',
  })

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
          'Gateway is currently stopped. Click Refresh or open the panel to start it.',
          '网关当前未运行，可点击刷新或打开面板启动。',
        ),
    icon: 'globe',
    badges: [
      {
        text: running ? utils.t(locale, 'Running', '运行中') : utils.t(locale, 'Stopped', '已停止'),
        tone: running ? 'success' : 'warning',
      },
    ],
    fields: fields,
    actions: actions,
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
  }

  var entry = __require("./index")
  if (typeof module !== "undefined" && module && module.exports) {
    module.exports = entry
  }
})()

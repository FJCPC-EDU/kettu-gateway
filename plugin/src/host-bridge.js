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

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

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

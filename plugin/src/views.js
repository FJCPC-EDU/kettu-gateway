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

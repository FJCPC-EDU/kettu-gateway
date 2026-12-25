// Port manifest: what is taken from the upstream yetone/magpie checkout and
// how it is adapted into Kettu's single-file custom view.
export const UPSTREAM_COMMIT = '4a359a7a6e7172ebfb11b539c80377bd4b443ba8'
export const UPSTREAM_REPO = 'https://github.com/yetone/magpie'
export const ASSETS_SUBDIR = 'internal/gui/assets'
export const SIZE_LIMIT = 5000000

// Navigation kept in Kettu (three groups, seven pages). Everything else in
// the upstream nav (Agents, Sessions, Library, Artifacts, Skydive, Settings)
// is stripped at build time.
export const NAV_GROUPS = ['models', 'insights', 'extend']
export const NAV_VIEWS = ['providers', 'routing', 'groups', 'gateway', 'usage', 'masking', 'plugins']

// Stylesheets loaded by upstream index.html, minus excluded plugins.
export const STYLE_FILES = [
  'app.css',
  'plugins/routing/routing.css',
  'plugins.css',
  'plugins/redact/redact.css',
  'context.css',
]

// Classic scripts loaded by upstream index.html (order matters), minus the
// excluded plugins (sessions, library, otel, skydive, search) and
// pluginpages.js (it creates iframes for community plugin pages, which Kettu
// forbids) and start.js (replaced by ui/adapt/start.js).
export const CORE_SCRIPTS = [
  'compat.js',
  'layout.js',
  'theme.js',
  'fonts.js',
  'webzoom.js',
  'i18n.js',
  'kernel.js',
  'plugins/gateway/keys.js',
  'plugins/gateway/client.js',
  'plugins/routing/i18n.js',
  'plugins/routing/client.js',
  'plugins/usage/i18n.js',
  'plugins/usage/client.js',
  'plugins/redact/i18n.js',
  'plugins/redact/client.js',
  'plugins/routing/purposes.js',
  'app.js',
  'plugins.js',
  'context.js',
  'plugins/usage/page.js',
  'plugins/redact/page.js',
  'plugins/redact/demo.js',
  'plugins/gateway/settings.js',
  'plugins/routing/settings.js',
  'plugins/routing/saved.js',
  'plugins/routing/sharecard.js',
  'plugins/routing/proof.js',
  'plugins/redact/settings.js',
]

export const I18N_FILES = new Set([
  'i18n.js',
  'plugins/routing/i18n.js',
  'plugins/usage/i18n.js',
  'plugins/redact/i18n.js',
])

// Lazy modules (import("./x.js")) outside the seven pages that are not
// bundled: their import rejects and upstream falls back gracefully.
export const EXCLUDE_MODULE_PATTERNS = [
  /^plugins\/library\//,
  /^plugins\/sessions\//,
  /^plugins\/otel\//,
  /^plugins\/skydive\//,
  /^plugins\/search\//,
  /^pluginpages\.js$/,
  // Markdown math and mermaid renderers create <script>/<iframe> nodes and
  // load their engines from the network; a Kettu page allows neither. The
  // plugin README keeps the raw code blocks when these imports reject.
  /^mdmath\.js$/,
  /^mdmermaid\.js$/,
  // agent-only lazy modules that never render on the seven Kettu pages
  /^agent(?!modelpick\.js$)(?:s)?[A-Za-z]*\.js$/,
  /^agent-.*\.js$/,
  /^tray(default|windows|usage|snooze)?\.js$/,
]

// Top-level functions owned by excluded plugins; app.js's renderSettings
// and included settings renderers reach them. No-ops keep the embedded
// settings blocks working (libWay returns [] and is special-cased in the
// build script).
export const STUB_FUNCTIONS = [
  'renderOTel',
  'renderSessionReads',
  'renderSessionTerminal',
  'renderGatewayKeep',
  'loadSessionReads',
  'renderSearch',
  'libWay',
]

export const RUNTIME_FILES = {
  guard: 'ui/runtime/guard.js',
  bridge: 'ui/runtime/bridge.js',
  relocate: 'ui/runtime/relocate.js',
  appHelpers: 'ui/runtime/app-helpers.js',
  boot: 'ui/runtime/boot.js',
}

export const ADAPT_FILES = {
  start: 'ui/adapt/start.js',
  extraI18n: 'ui/adapt/extra-i18n.js',
}

export const THEME_FILES = ['ui/theme/kettu.css', 'ui/theme/shell.css']
export const GOLDEN_FILE = 'ui/mock/golden.json'

/* Hydrate before constructing the app. Its plugin registrations create the
 * destination nodes needed by relocate, then expose classic-script globals. */
(function () {
  'use strict'
  let started = false
  window.__kgBoot = async function () {
    if (started) return
    started = true
    const bridge = window.__kgBridge
    try {
      if (document.hidden) await new Promise(bridge.whenVisible)
      const { migrationIssue } = await bridge.ready()
      if (document.hidden) await new Promise(bridge.whenVisible)
      const app = window.__kgApp()
      window.__kgRelocate()
      for (const [name, fn] of Object.entries(app.exports)) {
        try { window[name] = fn } catch { /* non-writable global */ }
      }
      app.afterBoot()
      migrationIssue.then(issue => {
        if (!issue) return
        bridge.whenVisible(() => {
          const zh = (window.__kgLocale || window.bootPrefs.lang) === 'zh'
          if (issue === 'report') {
            bridge.notify(zh ? '旧配置导入未完成，请检查 migration-report.json。' : 'Legacy import incomplete. Check migration-report.json.', 'err')
          } else {
            bridge.notify(zh ? '未能完成旧配置迁移检查。' : 'Could not complete the legacy migration check.', 'err')
          }
        })
      })
    } catch (error) {
      console.error('[kettu-gateway] boot failed', error)
      bridge.whenVisible(() => window.__kgBootError(error))
    }
  }
})()

'use strict'

// Forward native event notifications to the page: coalesce by event name
// (newer replaces older), flush at most one event per 100 ms slot (<= 10/s)
// with the same priority order as the Go bridge emitter.
var EVENT_GAP_MS = 100
var EVENT_PRIORITY = ['migration.done', 'plugin.install', 'state', 'usage']

function hasOwn(obj, key) {
  return Object.prototype.hasOwnProperty.call(obj, key)
}

function createEventQueue(broadcast, options) {
  var opts = options || {}
  var gap = typeof opts.gapMs === 'number' ? opts.gapMs : EVENT_GAP_MS
  var pending = Object.create(null)
  var timer = null
  var lastFlushAt = -1e12

  function hasPending() {
    for (var k in pending) {
      if (hasOwn(pending, k)) return true
    }
    return false
  }

  function pick() {
    for (var i = 0; i < EVENT_PRIORITY.length; i++) {
      var name = EVENT_PRIORITY[i]
      if (hasOwn(pending, name)) return name
    }
    var keys = Object.keys(pending)
    return keys.length > 0 ? keys[0] : ''
  }

  function schedule() {
    if (timer) return
    var wait = gap - (Date.now() - lastFlushAt)
    if (wait <= 0) {
      flush()
      return
    }
    timer = setTimeout(function () {
      timer = null
      flush()
    }, wait < 1 ? 1 : wait)
  }

  function flush() {
    timer = null
    var name = pick()
    if (!name) return
    var data = pending[name]
    delete pending[name]
    lastFlushAt = Date.now()
    try {
      broadcast(name, data)
    } catch (e) {
      /* page delivery is best effort */
    }
    if (hasPending()) schedule()
  }

  function enqueue(name, data) {
    if (!name) return
    pending[name] = data
    schedule()
  }

  function clear() {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    pending = Object.create(null)
  }

  return {
    enqueue: enqueue,
    clear: clear,
    pendingCount: function () {
      return Object.keys(pending).length
    },
  }
}

module.exports = {
  createEventQueue: createEventQueue,
  EVENT_GAP_MS: EVENT_GAP_MS,
  EVENT_PRIORITY: EVENT_PRIORITY,
}

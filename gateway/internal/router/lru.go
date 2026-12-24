package router

import (
	"container/list"
	"sync"
)

const defaultMaxStickySessions = 2048

type stickyEntry struct {
	key    string
	target string
}

// stickyLRU remembers the last successful target for active sessions/turns with a fixed capacity
// to prevent unbounded memory growth.
type stickyLRU struct {
	mu    sync.Mutex
	cap   int
	ll    *list.List
	items map[string]*list.Element
}

func newStickyLRU(capacity int) *stickyLRU {
	if capacity <= 0 {
		capacity = defaultMaxStickySessions
	}
	return &stickyLRU{
		cap:   capacity,
		ll:    list.New(),
		items: make(map[string]*list.Element, capacity),
	}
}

func (c *stickyLRU) get(key string) (string, bool) {
	if key == "" {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		c.ll.MoveToFront(elem)
		return elem.Value.(*stickyEntry).target, true
	}
	return "", false
}

func (c *stickyLRU) put(key, target string) {
	if key == "" || target == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		c.ll.MoveToFront(elem)
		elem.Value.(*stickyEntry).target = target
		return
	}
	elem := c.ll.PushFront(&stickyEntry{key: key, target: target})
	c.items[key] = elem
	if c.ll.Len() > c.cap {
		tail := c.ll.Back()
		if tail != nil {
			c.ll.Remove(tail)
			delete(c.items, tail.Value.(*stickyEntry).key)
		}
	}
}

func (c *stickyLRU) remove(key string) {
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		c.ll.Remove(elem)
		delete(c.items, key)
	}
}

func (c *stickyLRU) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

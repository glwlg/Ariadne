package networkmonitor

import "sync"

type processCacheKey struct {
	pid        uint32
	createTime uint64
}

type processIdentityCache struct {
	mu      sync.Mutex
	entries map[processCacheKey][2]string
}

func newProcessIdentityCache() *processIdentityCache {
	return &processIdentityCache{
		entries: make(map[processCacheKey][2]string),
	}
}

func (c *processIdentityCache) resolve(
	key processCacheKey,
	active map[processCacheKey]struct{},
	lookup func(uint32) [2]string,
) [2]string {
	if active != nil {
		active[key] = struct{}{}
	}
	c.mu.Lock()
	if cached, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return cached
	}
	c.mu.Unlock()

	resolved := lookup(key.pid)
	c.mu.Lock()
	c.entries[key] = resolved
	c.mu.Unlock()
	return resolved
}

func (c *processIdentityCache) evictExcept(active map[processCacheKey]struct{}) {
	c.mu.Lock()
	for key := range c.entries {
		if _, ok := active[key]; !ok {
			delete(c.entries, key)
		}
	}
	c.mu.Unlock()
}

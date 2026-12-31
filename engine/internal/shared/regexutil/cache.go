// Package regexutil shares bounded caches for expressions built from source identifiers.
package regexutil

import (
	"container/list"
	"regexp"
	"sync"
)

const maxPatterns = 128

// Cache retains recently used expressions. Callers quote literal fragments before
// assembling a pattern and must not modify the compiled expression.
type Cache struct {
	mu       sync.Mutex
	maxBytes int
	recent   list.List
	entries  map[string]*list.Element
}

func NewCache(maxBytes int) *Cache {
	return &Cache{maxBytes: maxBytes, entries: make(map[string]*list.Element)}
}

func (cache *Cache) lookup(pattern string) *regexp.Regexp {
	if entry := cache.entries[pattern]; entry != nil {
		cache.recent.MoveToFront(entry)
		return entry.Value.(*regexp.Regexp)
	}
	return nil
}

// MustCompile accepts syntactically valid expressions only.
func (cache *Cache) MustCompile(pattern string) *regexp.Regexp {
	if len(pattern) > cache.maxBytes {
		return regexp.MustCompile(pattern)
	}
	cache.mu.Lock()
	known := cache.lookup(pattern)
	cache.mu.Unlock()
	if known != nil {
		return known
	}
	compiled := regexp.MustCompile(pattern)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if existing := cache.lookup(pattern); existing != nil {
		return existing
	}
	if cache.recent.Len() >= maxPatterns {
		oldest := cache.recent.Back()
		delete(cache.entries, oldest.Value.(*regexp.Regexp).String())
		cache.recent.Remove(oldest)
	}
	cache.entries[pattern] = cache.recent.PushFront(compiled)
	return compiled
}

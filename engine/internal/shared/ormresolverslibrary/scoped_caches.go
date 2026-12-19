// Port of lib/performance/orm/scoped-caches.ts.
package ormresolverslibrary

// Watch mode and the editor reuse the syntax trees of unchanged files in the next program, so a fact
// derived through a checker or a program is cached under that checker or program, never under a
// syntax node alone.

// CacheWithin is cacheWithin of scoped-caches.ts: the cache that scope (a checker or a program) owns inside caches. The
// WeakMaps of the TS become plain maps owned by the caller (no package-level state).
func CacheWithin[Scope comparable, Key comparable, Value any](caches map[Scope]map[Key]Value, scope Scope) map[Key]Value {
	cache, found := caches[scope]
	if !found {
		cache = map[Key]Value{}
		caches[scope] = cache
	}
	return cache
}

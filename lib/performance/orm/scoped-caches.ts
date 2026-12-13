// Watch mode and the editor reuse the syntax trees of unchanged files in the next program, so a fact
// derived through a checker or a program is cached under that checker or program, never under a
// syntax node alone.

/** The cache that `scope` (a checker or a program) owns inside `caches`. */
function cacheWithin<Scope extends object, Key extends object, Value>(
  caches: WeakMap<Scope, WeakMap<Key, Value>>,
  scope: Scope,
): WeakMap<Key, Value> {
  let cache = caches.get(scope);
  if (!cache) {
    cache = new WeakMap<Key, Value>();
    caches.set(scope, cache);
  }
  return cache;
}

export { cacheWithin };

---
section: Fixed
---

- `await-before-early-exit` no longer reports, or offers to move, a cancellation guard that runs after the await on purpose, such as `if (cancelled) return` for a flag a cleanup function sets, `if (signal.aborted) throw ...` or `if (!isMounted()) return`.
- `retry-without-backoff` no longer reports helper functions imported from `axios-retry` such as `exponentialDelay`, counts a quoted `'retryDelay'` key, ignores loops whose catch ends in `throw`, `return` or `break` and has no `continue` that starts another attempt, and no longer treats names such as `entries` or `countries` as retry counters.
- `json-parse-unguarded` now treats a fixed file read through `import.meta.dirname` or `new URL('./file.json', import.meta.url)` as bundled with the code, as it already did for `__dirname`.
- `stream-pipe-unhandled-error` now reports `readable.pipe(destination, { end: false })` like the one-argument form.
- `serial-awaits-in-literal` now reports a literal whose second awaited value is not a call, such as `[await loadA(), await pending, await loadC()]`.

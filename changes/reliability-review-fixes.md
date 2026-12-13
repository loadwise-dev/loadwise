---
section: Fixed
---

- `loop-index-past-length` no longer reports a sentinel loop that falls back with `text[i] || ','`, `text[i] && …` or `case undefined:`, and its fix declines such a loop instead of dropping the pass that flushes the last item.
- `solid-effect-writes-read-signal` no longer reports arithmetic or a template built only from other signals (such as `setTotal(price() * quantity())`), which Solid's equality check settles after one run.
- The Solid, Angular, Vue and Svelte async effect rules no longer report a signal or ref read again after an `await` when the effect already read it before the `await`, the usual stale-response guard.
- `react-effect-sets-state-every-render` now reports `setCount(count + 1)` in an effect with no dependency array, not only the updater form.
- `child-process-without-error-listener` no longer treats an argument array or options variable as the callback, so `execFile(file, args)` and `exec(command, options)` are reported like their literal forms.
- `uncaught-exception-continues` matches shutdown calls by whole words, so a handler that only calls `reportCrash(error)`, `stats.recordStopwatch()` or `element.closest()` is reported, while `gracefulShutdown()`, `server.shutDown()`, `server.close()` and an aliased `exit` import still count.
- `unguarded-boundary-access` no longer reports a read after the same value was schema-validated in the function (`schema.validate(req.body)`), and its message quotes a read split across lines on one line, cut at 60 characters.
- `unchecked-json-cast` no longer counts `isNaN`, `isFinite`, `Number.isFinite`, `Date.parse`, `Object.is` or `path.parse` as validation of the cast value.
- `switch-not-exhaustive` names a missing enum member as `Color.Blue` instead of its value.
- `file-handle-not-closed`, `query-runner-not-released`, `browser-not-closed` and `db-pool-client-not-released` now report a resource released only in a `catch` block, with a message saying the success path leaves it open.
- `async-array-predicate`, `async-promise-executor`, `numeric-array-default-sort` and `sql-insert-truncated-at-semicolon` skip vendored and generated files like the other reliability rules, and every reliability rule now skips `vendored/` and `compiled/` folders.
- `vite-env-missing-prefix` and `expo-env-missing-prefix` read and parse the project's Vite and Babel configs once per scan instead of once per source file, and the signal mutation rules no longer analyse files that only mention a word containing "lit".

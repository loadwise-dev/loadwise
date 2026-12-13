---
section: Fixed
---

- `ssrf-request-url` reports a required HTTP client called directly (`const got = require('got'); got(url)`), recognises `request`, `request-promise` and `postman-request`, and no longer reports a named options object with a fixed `url` because another field such as `data: req.body` comes from the request.
- `nosql-operator-injection` no longer treats Hono's `c.req.query('name')`, which is always a string, as object-capable.
- Taint tracing credits an allowlist guard inside arrow callbacks created after it and on a `let` that is never reassigned, follows a later plain overwrite such as `id = parseInt(id, 10)` unless a callback or other function also writes the variable, traces array callback parameters (`req.body.files.forEach((name) => ...)`) like `for...of` variables, drops the taint after `.map(Number)` or `.filter(Number.isInteger)`, and follows calls into anonymous default exports, `module.exports = function` helpers and local aliases.
- SQL rules recognise awaited database factories (`await mysql.createConnection()`, `await open(...)`) and `pool.promise()` without installed types, and accept the mysql driver's `escapeId` helper as fixed SQL text, and its `escape` helper only for a value that cannot be an object (`String(...)`, `Number(...)`, a string or template literal, or a string, number, boolean or bigint type), because `escape()` expands an object such as `{ "password": 1 }` into an always-true comparison.
- Changing `LOADWISE_TAINT_CALL_HOPS` within one process no longer reuses return summaries cut at the previous limit.
- `regex-catastrophic-backtracking` reports polynomial patterns whose separator the surrounding repeats also match, such as `^(.*),(.*),(.*)$` and `(.*a){10}$`.
- `regex-from-input` reports `.match`, `.search` and `.matchAll` on untyped request text in JavaScript.
- `drizzle-scope-unverified` checks that every inserted row sets the scope field instead of asking to review the query shape.

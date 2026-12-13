---
section: Fixed
---

- `password-hash-sync-in-async` in `perf --watch` now follows async callers of a sync hash helper that are added or removed in another file, instead of keeping the answer from the first refresh.
- `json-stringify-in-loop` no longer reports serializing each item for a store or queue, such as `redis.set(key, JSON.stringify(row))`, `queue.add(name, JSON.stringify(job))` or `storage.setItem(key, JSON.stringify(item))`.
- `http-call-without-timeout` and `sequential-http-in-loop` now check request handlers and Next.js data functions in `.tsx` and `.jsx` files, such as a Remix loader or `getServerSideProps`, while components and `'use client'` modules stay quiet.
- `node-sync-crypto-in-async` now reports `crypto.pbkdf2Sync` and the other sync crypto calls in a plain `(req, res)` request handler.
- `node-event-listener-leak` no longer reports a listener on a child process or `new EventEmitter()` that a request handler creates and never hands to anything else.
- A sync file call in a request handler keeps its default level when the file is named like a one-off task, such as `export.controller.ts`.
- `check-then-update-race` now reports a Redis value parsed at the read, such as `const n = Number(await redis.get(key))`, and the inline `redis.set(key, Number(await redis.get(key)) + 1)`.
- `webhook-missing-idempotency-check` now accepts `const [claimed] = ...returning(); if (!claimed) return;`, a guard that throws, and `claimed.length == 0` or `< 1` checks as an atomic claim.
- `Math.max(1, take)` no longer counts as an upper bound on a request page size.
- `var` and `let` requires that are never reassigned, and an untyped `require('bcrypt')` or `require('mongoose')`, are now recognized by the sync-call, password-hashing and Mongoose lean rules.
- `http-call-without-timeout` now reports a Node `http`/`https` request whose `timeout` option or `'timeout'` listener never destroys the request, since the option only emits an event.

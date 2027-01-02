---
id: redundant-promise-wrapper
title: redundant-promise-wrapper
description: "A new Promise only forwards another promise to resolve and reject."
checker: maintainability
group: "What gets checked"
impact: low
fixable: manual
---

## What it flags

The rule flags a `new Promise(...)` whose executor only forwards another promise using `source.then(resolve, reject)`, `source.then(resolve).catch(reject)` or `source.then(resolve)`. The source can be any expression, including a call such as `api.get(url)`. If the executor omits the rejection handler, the outer promise can stay pending when the inner promise fails.

It stays quiet when the executor does other work (for example `setTimeout(resolve, ms)` or transforming the value before `resolve`), when it has more than one statement, and when `Promise` is imported or declared in the file. An async executor is reported by the reliability rule [async-promise-executor](../reliability/async-promise-executor.md).

## How to review

Return an existing native promise directly when obtaining it cannot throw synchronously and callers do not need a distinct promise.

The executor converts synchronous exceptions into rejections. For example, if the executor calls `request(JSON.parse(raw)).then(resolve, reject)`, returning that request directly from a regular function lets invalid JSON throw before callers can attach `.catch()`. Evaluate the whole expression inside an async function to preserve rejection handling.

```ts
async function load(raw: string) {
  return request(JSON.parse(raw));
}
```

For an existing thenable, `Promise.resolve(source)` can produce a native promise. It cannot catch an exception thrown while evaluating its argument. There is no automatic fix.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "redundant-promise-wrapper": "off" }
}
```

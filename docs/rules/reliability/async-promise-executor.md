---
id: async-promise-executor
title: async-promise-executor
description: "The built-in Promise constructor is given an async executor."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

`new Promise(async (resolve) => ...)` starts an async executor. The constructor discards the executor's returned promise. The caller's `.catch()` observes the outer promise. If the executor rejects without forwarding the error through `reject`, the outer promise can remain pending and the caller's handler never runs.

The rule reports an escaping await, throw, or returned thenable when its failure can leave callers pending. Returning a thenable from inside a `try` lets the async executor adopt it after leaving that handler. Using `return await` sends its rejection through the local `catch`.

Use `loadwise rel --include-contextual` to see cases where an unexpected synchronous failure could reject the ignored executor promise, a catch already settled the outer promise before later work failed, or an armed timer can still settle callers after a failure. A plain, non-abortable `node:timers/promises` delay with a numeric delay and a primitive result also does not by itself imply an escaping rejection.

When the only consumer is a two-way `Promise.race` with an independent timer, the rule can mark the finding contextual. The timer gives that caller a way to settle. The executor can still produce an unhandled rejection, and any separate consumer of the original promise could wait indefinitely.

The rule leaves quiet code whose failures are forwarded, such as an executor that awaits work in a `try` and calls the original `reject` first in its `catch`. The rule examines discarded rejections. It does not verify that every successful path settles the outer promise.

## How to review or fix

Return the async operation directly when its promise represents the intended result. For a callback-based API that still needs an executor, keep the executor synchronous and explicitly settle the outer promise on both success and failure.

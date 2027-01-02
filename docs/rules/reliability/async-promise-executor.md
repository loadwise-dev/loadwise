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

An unguarded library call can confirm a pending caller only if the executor awaits it before settlement. After an unconditional `resolve()` or `reject(error)`, a later await is contextual. An explicit throw can still reject the ignored executor promise. Use `--all-findings` to review that warning. A conditional call to `resolve` or a call that adopts another promise does not prove settlement.

Other contextual cases include an unexpected synchronous failure, a catch that already settled the outer promise before later work failed, and an armed timer that can still settle callers after a failure. A plain, non-abortable `node:timers/promises` delay with a numeric delay and a primitive result also does not by itself imply an escaping rejection.

When the only consumer is a two-way `Promise.race` with an independent timer, the rule can mark the finding contextual. The timer gives that caller a way to settle. The executor can still produce an unhandled rejection, and any separate consumer of the original promise could wait indefinitely.

The rule accepts a catch that immediately settles the outer promise on every branch, for example with `reject(error)` or a primitive fallback such as `resolve(false)`. A catch that records an error before a shared `resolve(result)` can still receive a contextual warning because the recovery code could throw. The rule examines discarded rejections. It does not verify that every successful path settles the outer promise.

This rule is hidden by default except when Loadwise confirms the following behavior. An unguarded operation can reject the async executor's ignored promise before the caller's promise settles. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Return the async operation directly when its promise represents the intended result. For a callback-based API that still needs an executor, keep the executor synchronous and explicitly settle the outer promise on both success and failure.

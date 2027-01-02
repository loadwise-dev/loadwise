---
id: swallowed-error
title: swallowed-error
description: "A catch block drops the error and the code after the try carries on as if it succeeded."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

A JS/TS `catch` block in non-test code is empty, or only calls `console.*`, `logger.*` or `this.logger.*` while the code after the `try` carries on as if it had succeeded. A comment inside the block, a comment directly above the `try` that explains the error handling (for example `// Optional cache write; ignore failures` or `// Fall back to built-in settings.`), an optional `require()` or `import()` probe, a cleanup in a `finally` or `catch` block, and a `try` made only of `close`, `destroy`, `release`-style calls are accepted. A catch that rethrows, returns or records a failure is not reported.

A comment above the `try` that does not mention errors or a fallback, such as a section heading like `// Save invoice`, does not excuse the catch.

A `.catch()` callback on a promise is checked the same way. The rule reports an arrow function or function expression with a block body that is empty or only logs, when the receiver is a promise: `new Promise(...)`, a `Promise.*()` call, a `fetch()` call, a `.then()`, `.catch()` or `.finally()` chain, or a variable or parameter declared as `Promise` or `PromiseLike`. It also checks concise logging arrows such as `.catch(error => console.error(error))` when the caller carries on. Directly returning that chain passes the callback result back as a fallback. Comments inside the callback, explanatory comments above the statement and cleanup in a `finally` or `catch` block excuse it. A callback that returns a fallback value, rethrows or records the error is not reported. A callback whose logged message explains the fallback, such as `console.warn("falling back to defaults")`, is also not reported. A `catch` method on an object that is clearly not a promise is not reported, but a `.then()` chain is recognized by name, so a non-promise object that exposes `then()` can still match.

An empty catch at the end of a function is accepted when the `try` ends with a value return and there is no `finally` block. The declared return type must be a union with an explicit `undefined` member, such as `string | undefined`, or an async function's `Promise` of such a union, such as `Promise<string | undefined>`.

The rule is meant for authored source, so it skips copied bundles: static assets, vendored and compiled directories, and JavaScript files with a bundle banner. A bundle banner is a leading `/*! For license information please see <name>.LICENSE.txt */` comment, or a `/*!` or `@license` comment that starts with a name and version number. A plain license comment, or one that only mentions license information, is not enough to skip a file.

Lower-priority cases are marked contextual, such as a rejection observer that still forwards the original promise, optional warmup, or logged cache cleanup after a successful operation. A failed JSON parse can also leave a local variable undefined. If every later read uses optional chaining, check whether the caller expects that fallback. An unconditional read like `config!.name` still throws when the parse fails.

A detached task inside a function may log its rejection in a concise arrow or a single logging statement. Logging just the error message gives less information than logging the whole error. Check whether the caller needs to know the task failed, especially when it awaits the result.

At a script entry point, a chain such as `run().then(() => console.log('Done')).catch(error => console.error(error))` can report success to automation after a failure. In Node.js, set `process.exitCode = 1` in the failure handler if the command failed.

This rule is hidden by default except when Loadwise confirms the following behavior. The catch hides a failure from the caller. The enclosing promise stays pending after a synchronous throw, or the command logs its rejection without setting a failing exit status. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Example from the editor

### Flagged example

```typescript
try {
  await saveOrder(order);
} catch {}
notifyCustomer(order);
```

### Possible rewrite

```typescript
try {
  await saveOrder(order);
} catch (error) {
  throw new OrderNotSavedError(order.id, { cause: error });
}
```

Handle, rethrow or report the error so the code after the try does not run as if it succeeded.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "swallowed-error": "off" }
}
```

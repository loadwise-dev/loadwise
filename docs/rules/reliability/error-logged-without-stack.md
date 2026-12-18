---
id: error-logged-without-stack
title: error-logged-without-stack
description: "A catch block logs only error.message, or passes the error after a pino message, so the stack trace is lost."
checker: reliability
group: "Source rules"
impact: low
fixable: manual
---

## What it flags

A `catch (err)` block that reads `err` only as `err.message` inside a `console` or logger `error`/`fatal` call, and neither rethrows nor exits, loses the stack and any `cause`. A conditional throw or exit leaves other paths running, so a message-only log outside that branch is still reported. A statement of the catch block that sets `process.exitCode` to a literal non-zero code counts as exiting unless a later assignment may clear it. Log the error object itself. A block that also reads `err.code`, `err.stack` or passes `err` on is skipped.

A logger is recognised by its name (`console`, or `logger` or `log` with an optional leading underscore) or by the library that declares the called method: pino, winston, bunyan, log4js, loglevel, consola, signale, nestjs-pino and the NestJS `Logger`.

With pino, `logger.error('payment failed', err)` is also reported: pino uses arguments after a string message only as values for its format placeholders, which drop the error or turn it into text (`%s`, `%j` and `%o` all lose the stack), so the stack never reaches the log. Any string message counts (a literal, a template, a `string` value or a union of string types), and so does an error nested in an object or array after it (`logger.error('failed', { err })`). Write `logger.error({ err }, 'payment failed')`. A logger created with `hooks` (which can rewrite the arguments) or with options that cannot be read is skipped. A hook set to `undefined`, including through shorthand, leaves the default behavior in place. The creation is followed through `const` aliases, parent loggers (whose `child` bindings are not options), imports from other files, destructuring and object-literal properties, and every write to a class logger property, and a destructured logger whose source cannot be read is skipped too. A logger held in a `let` or `var`, which may be replaced, and a block that rethrows or exits are skipped. bunyan is left out of this check because it formats extra arguments into the message, stack included, and winston because whether it keeps the stack depends on its `format` configuration.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "error-logged-without-stack": "off" }
}
```

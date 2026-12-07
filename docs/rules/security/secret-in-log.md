---
id: secret-in-log
title: secret-in-log
description: "A log statement can expose a credential, token, or other secret."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A password, token, key or authorization value is passed to a logger call. Logging a whole request body or headers object is contextual.

A logger is recognised by its name (`console`, `log`, `logger`, `_logger` or a name ending in `Logger`) or, whatever it is called, by the library that declares the called method: pino, winston, bunyan, log4js, loglevel, consola, signale, nestjs-pino and the NestJS `Logger`. Without installed types, the module objects that are loggers themselves count too: `winston.info(...)`, `consola.warn(...)`, loglevel, signale and the static NestJS `Logger`. A library logger's `child({ apiKey })` is also checked, because the bindings are written into every later line. A `child` call with a second argument is not checked at all, since that argument may hold pino's `redact` option, and neither is a `child` call on a logger created in the same file with a `redact` option (or with options that cannot be read), which the child inherits. That logger is followed through `const` aliases and parent loggers; a `let` or `var` logger may be replaced, so its `child` calls are not checked.

Not covered: loggers of other libraries that are not named like a logger, and methods outside `log`, `info`, `debug`, `warn`, `error`, `verbose`, `trace` and `fatal` (such as consola's `success` or log4js's `mark`). A logger-wide pino `redact` setting is not read, so a redacted path is still reported.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "secret-in-log": "off" }
}
```

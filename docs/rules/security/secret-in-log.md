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

A logger is recognised by its name (`console`, `log`, `logger`, `_logger` or a name ending in `Logger`) or, whatever it is called, by the library that declares the called method: pino, winston, bunyan, log4js, loglevel, consola, signale, nestjs-pino and the NestJS `Logger`. Without installed types, the module objects that are loggers themselves count too: `winston.info(...)`, `consola.warn(...)`, loglevel, signale and the static NestJS `Logger`. A library logger's `child({ apiKey })` is also checked, because the bindings are written into every later line; bindings held in a `const` object or spread into the call (`child(bindings)`, `child({ ...bindings })`) are read too and reported at the call. A later named property replaces an earlier binding of the same name in readable spreads. For pino, a secret whose key is covered by a `redact` path (a path whose last segment names the key or is `*`) set on the child's own options or on any logger it descends from is skipped, as is a child whose logger options cannot be read. Those options are followed through `const` aliases, parent loggers, imports from other files, destructuring and object-literal properties, and every write to a class logger property; a `let` or `var` logger may be replaced, so its `child` calls are not checked. Other libraries have no `redact` option, so their child bindings are always checked.

Not covered: loggers of other libraries that are not named like a logger, and methods outside `log`, `info`, `debug`, `warn`, `error`, `verbose`, `trace` and `fatal` (such as consola's `success` or log4js's `mark`). A logger-wide pino `redact` setting is read only for `child` bindings, so a redacted path passed to a log method is still reported.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "secret-in-log": "off" }
}
```

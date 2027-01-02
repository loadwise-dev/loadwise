---
id: secret-in-log
title: secret-in-log
description: "A log statement can expose a credential, token, or other secret."
checker: security
group: "Rules"
impact: high
fixable: inline
---

## What it flags

A password, token, key or authorization value is passed to a logger call. Logging a whole request body or headers object is contextual.

A logger is recognised by its name (`console`, `log`, `logger`, `_logger` or a name ending in `Logger`) or, whatever it is called, by the library that declares the called method: pino, winston, bunyan, log4js, loglevel, consola, signale, nestjs-pino and the NestJS `Logger`. Without installed types, the module objects that are loggers themselves count too: `winston.info(...)`, `consola.warn(...)`, loglevel, signale and the static NestJS `Logger`. A library logger's `child({ apiKey })` is also checked, because the bindings are written into every later line; bindings held in a `const` object or spread into the call (`child(bindings)`, `child({ ...bindings })`) are read too and reported at the call. A later named property replaces an earlier binding of the same name in readable spreads. The checker also reads spread array items and direct getter returns. For pino, the checker matches a `redact` path against the full binding path, including nested properties, array indices and wildcard segments. Redacting a parent also covers its contents. An unsupported readable path cannot establish coverage, and an unresolved binding path requires a redaction wildcard that covers the entire binding. A child's own redactor replaces inherited settings. The checker keeps a finding when a known logger creation leaves the binding unredacted. It stays quiet when all visible creations cover it or could cover it through unreadable settings. Settings are followed through local `const` values, parent loggers, imports, destructuring, object-literal properties and class logger writes. A `let` or `var` logger may be replaced, so its child calls remain outside this check. Other libraries have no `redact` option, so their child bindings are always checked.

Not covered: loggers of other libraries that are not named like a logger, and methods outside `log`, `info`, `debug`, `warn`, `error`, `verbose`, `trace` and `fatal` (such as consola's `success` or log4js's `mark`). A logger-wide pino `redact` setting is read only for `child` bindings, so a redacted path passed to a log method is still reported.

By default only a finding marked `confidence: "confirmed"` shows: the logged expression itself is a `password`, `passwd`, `accessToken`, `refreshToken`, `idToken`, `apiKey`, `privateKey`, `cardNumber`, `cvv` or `ssn` text, or a secret-named `process.env` variable. These do not confirm: a value that was masked or cut to a few characters, a fixed text such as `'set'`, a database record, a validation message or label (`errors.password`), a log behind a development switch, a logger that masks what it writes, or a named property in a project that configures log redaction. A finding with other context, such as test code or a script, stays hidden. The rest of this rule's findings are hidden by default too: they appear with `--all-findings` and in `loadwise agent triage --include-review-first`. Set the rule to `"warn"` or `"error"` under `rules` in the Loadwise config to show all of them. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. A value named as a password, API key, private key, access, refresh or ID token, card detail or social security number, or a secret environment variable, is logged as it is. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "secret-in-log": "off" }
}
```

---
id: hardcoded-secret
title: hardcoded-secret
description: "The source supplies a literal credential or cryptographic secret."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

A known credential shape (`sk_live_`, `AKIA...`, `ghp_`, private keys), a string literal used as a JWT, HMAC or session signing key, or a high-entropy value assigned to a secret-named variable or property. Explicit template placeholders (such as `changeme`, `your-secret-here`, or `<token>`), documentation examples and test sources are skipped; placeholder-word literals are still reported when used in runtime `config` files or as `process.env` fallbacks, including an unfilled phrase ending in `here` such as `session_cookie_secret_key_here`. Low-entropy named values are contextual. A weak literal JWT key is reported as `jwt-weak-secret-literal` instead, when that rule is enabled.

A password in a connection URL's user information (`postgres://app:Tr0ub4dor-8cZx@db/app`) is reported when it looks generated: at least 8 characters, at least three of lowercase letters, uppercase letters, digits and symbols, and high entropy. This includes a template literal whose host is interpolated after the `@` (`` `postgres://app:Tr0ub4dor-8cZx@${host}/app` ``). Defaults and placeholders such as `postgres:postgres`, `user:password` or `<password>`, environment variable names, and template placeholders such as `{{db_password}}`, `$(DB_PASSWORD)`, `%DB_PASSWORD%` and `__DB_PASSWORD__` are not reported, and neither is an interpolated password (`${dbPassword}`).

An `Env.schema.secret()` string used only as generated validation source in the AdonisJS-style codemod pattern is contextual. The same string still counts as a credential warning when assigned as a runtime secret.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "hardcoded-secret": "off" }
}
```

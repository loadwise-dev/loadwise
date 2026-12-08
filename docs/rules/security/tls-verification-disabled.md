---
id: tls-verification-disabled
title: tls-verification-disabled
description: "A TLS client skips certificate or server hostname verification."
checker: security
group: "Rules"
impact: high
fixable: inline
---

## What it flags

A literal `rejectUnauthorized: false`, `strictSSL: false` or `NODE_TLS_REJECT_UNAUTHORIZED = '0'`. Under a non-production guard it is contextual; database `ssl` options count too. A Node TLS or HTTPS `createServer` call, or an HTTP/2 `createSecureServer` call, with `rejectUnauthorized: false` in an inline object literal or a `const` options binding used only as the server argument, is not flagged when `requestCert` is absent or `false`. Options held in `let` variables are still flagged. When `requestCert: true`, the finding states that client certificate verification is turned off.

The finding is also contextual inside a branch that runs only when the caller turns verification off through a function parameter, such as `if (options.rejectUnauthorized === false)`. Passing that options object to a helper that only reads it keeps the guard. A helper whose body Loadwise cannot see, or one that may change the option, drops it.

MongoDB driver and Mongoose connections are covered too: a literal `tlsAllowInvalidCertificates: true`, `tlsAllowInvalidHostnames: true` or `tlsInsecure: true`, and `sslValidate: false` (driver 4) in a file that uses MongoDB. A `mongodb://` or `mongodb+srv://` connection string, including a template literal starting with the scheme, is flagged when it sets one of the first three to `true`. The same non-production and opt-in rules make these contextual, for example inside `if (process.env.NODE_ENV !== 'production')`.

An inline Node HTTPS agent callback that discards the result of the built-in `tls.checkServerIdentity()` is also flagged. The callback must return a hostname verification error or handle it. The certificate chain can still be checked while the hostname error is lost. This case requires a manual fix.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "tls-verification-disabled": "off" }
}
```

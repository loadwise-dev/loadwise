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

A literal `rejectUnauthorized: false`, `strictSSL: false` or `NODE_TLS_REJECT_UNAUTHORIZED = '0'`. Under a non-production guard it is contextual; database `ssl` options count too. For example, `new https.Agent({ rejectUnauthorized: false })` is flagged and `new https.Agent({ rejectUnauthorized: true })` is not. A Node TLS or HTTPS `createServer` call, or an HTTP/2 `createSecureServer` call, with `rejectUnauthorized: false` in an inline object literal or a `const` options binding used only as the server argument, is not flagged when `requestCert` is absent or `false`. Options held in `let` variables are still flagged. When `requestCert: true`, the finding states that client certificate verification is turned off.

The finding is also contextual inside a branch that runs only when the caller turns verification off through a function parameter, such as `if (options.rejectUnauthorized === false)`. Passing that options object to a helper that only reads it keeps the guard. A helper whose body Loadwise cannot see, or one that may change the option, drops it.

MongoDB driver and Mongoose connections are covered too: a literal `tlsAllowInvalidCertificates: true`, `tlsAllowInvalidHostnames: true` or `tlsInsecure: true`, also under a computed key such as `['tlsInsecure']`, and `sslValidate: false` (driver 4) in a file that uses MongoDB. The first three are flagged in any file, since other TLS clients use the same names; the message names MongoDB only when the file mentions it. In a file that uses MongoDB, a member assignment such as `options.tlsInsecure = true` or `options.sslValidate = false` is flagged too. A `mongodb://` or `mongodb+srv://` connection string, in any letter case and including a template literal starting with the scheme, is flagged when it sets one of the first three to `true`. Percent-encoded names and values are decoded, and a substitution of a literal such as `${true}` is read as its value. An override in the client options, inline or in a `const` object, or in an object the options are spread into, silences the finding only when its value is a known boolean; a spread or a computed value may hold anything. The same non-production and opt-in rules make these contextual, for example inside `if (process.env.NODE_ENV !== 'production')`.

An inline Node HTTPS agent callback that discards the result of the built-in `tls.checkServerIdentity()` is also flagged. The callback must return a hostname verification error or handle it. The certificate chain can still be checked while the hostname error is lost. This case requires a manual fix.

For a URI finding, Loadwise checks precedence only for a MongoDB client constructor or a Mongoose connection function identified through the package binding. It reads an inline options literal or a local `const` object used only as that client argument.

By default only one proven form shows: `rejectUnauthorized: false` or `strictSSL: false` in an options object with no condition around it, or only one on `process.env`, an imported `env` module or constants made from them. These are not proven: a setting named as a request to skip verification, an address on this machine or a container network, a file that checks the peer certificate itself, an object with a spread, `checkServerIdentity` or `requestCert`, and an object spread into another. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. These TLS options accept any server certificate, so someone on the network path can read and change the traffic. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "tls-verification-disabled": "off" }
}
```

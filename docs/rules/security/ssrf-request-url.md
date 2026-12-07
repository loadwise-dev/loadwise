---
id: ssrf-request-url
title: ssrf-request-url
description: "Request data controls the destination of a server-side network request."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

An outgoing HTTP request whose URL or host comes from request data. A fixed origin with a request path, an enforced exact host allowlist on the parsed URL, or an SSRF-filtering agent is quiet.

A `URL` built from request data is also quiet when it is a `const` created with `new URL(...)` and its origin is overwritten before the request. Plain `=` assignments must set `protocol` and either `host` or both `hostname` and `port` to values that do not come from request data. Each assignment must be its own statement in the same block as the declaration, between the declaration and the request. The request can pass the variable itself, its `href`, `toString()` or `String(url)`. The finding stays when one of those fields is missing, set only inside an `if`, or set anywhere in the scope from request data, and also when the scope assigns `href` from request data or changes any of these fields with a compound assignment such as `+=`. Changing `pathname` or other fields does not matter.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "ssrf-request-url": "off" }
}
```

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

A ternary over a literal allowlist is also quiet, such as `HOSTS.includes(host) ? host : 'api.example.com'` or the negated form `!HOSTS.includes(host) ? 'api.example.com' : host`. `includes` and `has` are matched by name. `HOSTS` must be a non-empty array literal of strings, or `new Set([...])` of one, written inline or held in a `const`. The returned branch must repeat the checked expression exactly. The other branch is still traced, so a fallback from request data is reported.

A `URL` built from request data is also quiet when it is a `const` created with `new URL(...)` and its origin is overwritten before the request. Plain `=` assignments, written as `url.host` or `url['host']`, must set `protocol` and either `host` or both `hostname` and `port` to values that do not come from request data. Each assignment must be its own statement in the same block as the declaration, between the declaration and the request. The request can pass the variable itself, its `href`, `toString()` or `String(url)`. It can also pass a named options object, as in `axios.request(options)`, whose `url` field is one of those. That object must not set `baseURL`, `prefixUrl`, `origin`, `hostname` or `host`.

The finding stays when one of the origin fields above is missing, set only inside an `if`, or set anywhere in the scope from request data, and also when the scope assigns `href` or `origin` from request data, changes any of these fields with a compound assignment such as `+=`, or writes to the URL through a computed key such as `url[key]`. Changing `pathname` or other fields does not matter.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "ssrf-request-url": "off" }
}
```

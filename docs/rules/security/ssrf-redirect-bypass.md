---
id: ssrf-redirect-bypass
title: ssrf-redirect-bypass
description: "An outbound HTTP request with a dynamic URL does not disable redirects, allowing SSRF allowlist bypasses."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

An outbound HTTP request with a dynamic URL does not disable redirects (`redirect: 'error'` / `'manual'` or `maxRedirects: 0`), allowing SSRF allowlist bypasses.

A request to a fixed HTTP origin and path whose only request-derived parts are encoded query fields is reported at the contextual level, unless a redirect-like field (`next`, `redirect_uri`, `callback`, ...) carries request data or a value the rule cannot show is fixed. Literals, templates of fixed parts, `const` chains and imported constants count as fixed. For `fetch`, the options may set `method` to a literal and `headers`, `body`, `signal`, `cache`, `credentials` or `keepalive`; other options keep the default level.

Clients covered: global `fetch` and the `fetch` of undici and node-fetch, axios, got, ky (`ky(url)` and `ky.get(url)` and the other method shortcuts, checked like `fetch`: `redirect: 'manual'` or `'error'` turns redirects off) and superagent (`superagent.get(url)` and the other methods, which follow up to 5 redirects unless `.redirects(0)` is chained; HEAD requests start at 0). A superagent request is reported only when the chain is awaited or sent with `.then()`, `.catch()`, `.end()` or `.pipe()` where it is built, so a `.redirects(0)` added later cannot be missed, and a `.redirects()` count the rule cannot read stays quiet. ky instances from `ky.create()`/`ky.extend()` are left out because their redirect setting lives in the instance defaults. undici `request` and Node's `http`/`https` do not follow redirects, so they are out of scope.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "ssrf-redirect-bypass": "off" }
}
```

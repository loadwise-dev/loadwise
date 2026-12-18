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

Clients covered: global `fetch` and the `fetch` of undici and node-fetch, axios, got, ky (`ky(url)` and `ky.get(url)` or `ky['get'](url)` and the other method shortcuts, checked like `fetch`: `redirect: 'manual'` or `'error'` turns redirects off) and superagent (`superagent.get(url)` and the other methods, also on an agent from `superagent.agent()`, which follow up to 5 redirects unless `.redirects(0)` is chained or set on the agent; HEAD requests start at 0). The rule leaves directly exported agents and agents configured with `.use()` to manual review because another module or a plugin can change redirect defaults. A superagent request is reported only when it is sent where it is built: the chain is awaited or sent with `.then()`, `.catch()`, `.end()` or `.pipe()`, returned from an `async` function, or held in a `const` whose every use awaits or sends it, so a `.redirects(0)` added later cannot be missed. Only a `.redirects()` count that is a literal `0` (directly or through a `const`) turns redirects off; a count the rule cannot read is reported. ky instances from `ky.create()`/`ky.extend()` are left out because their redirect setting lives in the instance defaults. undici `request` and Node's `http`/`https` do not follow redirects, so they are out of scope.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "ssrf-redirect-bypass": "off" }
}
```

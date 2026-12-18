---
id: config-unsafe-security-header
title: config-unsafe-security-header
description: "A web server or hosting config sets a security header to a value that disables it, such as X-Frame-Options: ALLOWALL or CSP 'unsafe-eval'."
checker: security
group: "Rules"
impact: low
fixable: manual
---

## What it flags

A header the file explicitly sets to a value that removes its protection: `X-Frame-Options: ALLOWALL`, `X-Frame-Options: ALLOW-FROM ...` without a CSP `frame-ancestors` directive (modern browsers ignore `ALLOW-FROM`), and a `Content-Security-Policy` whose `script-src` (or `default-src` when there is no `script-src`) allows `'unsafe-eval'`. Read from Nginx, Apache, `vercel.json`, `netlify.toml` and `_headers` files.

A missing header is never reported, because a proxy, CDN or the application can add it. `Content-Security-Policy-Report-Only`, `'wasm-unsafe-eval'` and `'unsafe-eval'` in other directives are not reported. Impact is low: the header still leaves other defenses in place, and some dependencies need `eval`.

```nginx
add_header X-Frame-Options DENY always;
add_header Content-Security-Policy "script-src 'self'" always;
```

No automatic fix: a human decides.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "config-unsafe-security-header": "off" }
}
```

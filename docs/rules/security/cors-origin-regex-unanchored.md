---
id: cors-origin-regex-unanchored
title: cors-origin-regex-unanchored
description: "A CORS origin regex also accepts look-alike hosts."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

CORS `origin` regexes, and regex `.test` calls on the request origin, whose host can be prefixed (no `^`, `//` or `\.` before it), extended (no `$` after it) or has an unescaped dot. URL values passed to `new RegExp` count too. The `origin` option is checked for `cors`, `@koa/cors`, `@fastify/cors`, Nest `enableCors`, `cors:` options and h3 `handleCors`/`appendCorsHeaders`; Hono and AdonisJS take no regex origins. Without credentials it is contextual. The fix anchors and escapes a single-branch literal and needs review.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "cors-origin-regex-unanchored": "off" }
}
```

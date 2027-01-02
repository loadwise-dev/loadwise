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

This rule is hidden by default except when Loadwise confirms the following behavior. The pattern that decides which request origins are trusted also matches hosts outside the intended ones. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "cors-origin-regex-unanchored": "off" }
}
```

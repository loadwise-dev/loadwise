---
id: open-redirect
title: open-redirect
description: "An HTTP redirect destination is controlled by request data."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

A redirect target whose site comes from request data. A fixed origin or an enforced relative-path check can keep the target on site. A Referer target is contextual.

Redirects are recognized in Express, Fastify, Koa, Hono and Node responses (`redirect`, `location`, a `Location` header), Web `Response.redirect`, Next `NextResponse.redirect`, `redirect` and `permanentRedirect` from `next/navigation`, Remix and React Router `redirect`, NestJS `@Redirect()` handlers, SvelteKit `redirect(status, location)`, h3 and Nitro `sendRedirect(event, location)`, h3 2.x `redirect(location)` and the AdonisJS `response.redirect().toPath(location)` builder. AdonisJS `toRoute(name)` takes a route name, not a URL, and is not a sink. Nuxt `navigateTo(url, { external: true })` is left out: it runs in pages and route middleware, where no request source is traced.

A query-only redirect is contextual when the rule traces the configured-origin check and the redirect formatter to the same target. Pass `--include-contextual` to see these findings.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "open-redirect": "off" }
}
```

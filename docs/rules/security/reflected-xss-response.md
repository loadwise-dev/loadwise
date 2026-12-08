---
id: reflected-xss-response
title: reflected-xss-response
description: "An HTML response reflects request data without recognized escaping."
checker: security
group: "Rules"
impact: low
fixable: manual
---

## What it flags

Loadwise reports a direct request field interpolated into markup sent with Express `send` or `end` when the same response explicitly sets an HTML content type in the call chain or immediately preceding statement. A literal JSON or plain-text content type suppresses the finding. For `end`, the check requires a direct field or immutable alias. For `send`, transformed values and uncertain response types remain contextual. Koa response bodies also remain contextual.

The same markup check covers other frameworks. A direct request field is reported by default when the response is HTML by construction: Hono `c.html(…)`, a Web `Response` whose literal `headers` (an object or `[name, value]` pairs) set `Content-Type: text/html` (Next, Remix, SvelteKit), h3 `send(event, body, 'text/html')`, and a NestJS route method with `@Header('Content-Type', 'text/html')`. These sinks need no literal markup around the value, and a whole request object such as `getQuery(event)` in them stays contextual. Two forms are contextual because the content type depends on the version or platform: a string returned from an h3 `defineEventHandler` (HTML on h3 1.x and Nitro, plain text on h3 2.x) and a string returned from a NestJS route without `@Header` or with a computed content type (HTML on the Express adapter, plain text on Fastify). h3 handlers passed by name are followed, and imports from Nuxt's `#imports` count as h3. A NestJS route with `@Render`, `@Redirect`, `@Sse` or an injected `@Res()` without `passthrough: true` is skipped, as is an h3 handler whose own body calls a header setter such as `setResponseHeader`. AdonisJS `response.send(…)` is covered by the generic `send` check. Hono's `html` tagged template and h3 2.x `html()` escape their values and are not sinks.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "reflected-xss-response": "off" }
}
```

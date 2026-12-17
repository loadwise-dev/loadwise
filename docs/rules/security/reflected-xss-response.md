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

The same markup check covers other frameworks. A direct request field is reported by default when the response is HTML by construction: Hono `c.html(…)`, a Web `Response` whose literal `headers` (an object or `[name, value]` pairs) set `Content-Type: text/html` (Next, Remix, SvelteKit), h3 `send(event, body, 'text/html')`, and a NestJS route method with `@Header('Content-Type', 'text/html')`. These sinks need no literal markup around the value, and a whole request object such as `getQuery(event)` in them stays contextual. Two forms are contextual because the content type depends on the version or platform: a string returned from an h3 `defineEventHandler` (HTML on h3 1.x and Nitro, plain text on h3 2.x) and a string returned from a NestJS route without `@Header` or with a computed content type (HTML on the Express adapter, plain text on Fastify). Typed bare string returns also count as contextual.

h3 helpers are recognized through named and namespace imports, including Nuxt's `#imports`. A single literal content type set on the handler's event before a return in the same block determines the response type. Unrelated headers or conditional content-type writes leave the finding contextual. The Web Response check reads inline object and tuple spreads. Repeated Content-Type headers are contextual when a value is HTML or unresolved. Object keys with the same spelling still follow ordinary last-write ordering.

A NestJS route with `@Render`, `@Redirect`, `@Sse`, a referenced `@Next()`, or an injected `@Res()` with passthrough disabled is skipped. Readable constant passthrough options used only by the decorator allow the return check, and unknown passthrough remains contextual. AdonisJS `response.send(…)` is covered by the generic `send` check. Named Hono callbacks count when their bindings are stable, they are declared in the same file, and they are registered directly on a local `const` initialized with the Hono constructor. Hono's imported `html` tag is treated as escaping. Other tags passed to `c.html()` receive a contextual check.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "reflected-xss-response": "off" }
}
```

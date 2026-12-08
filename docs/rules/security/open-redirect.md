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

Redirects are recognized in Express, Fastify, Koa, Hono and Node responses (`redirect`, `location`, a `Location` header), Web `Response.redirect`, Next `NextResponse.redirect`, `redirect` and `permanentRedirect` from `next/navigation`, Remix and React Router `redirect`, NestJS `@Redirect()` handlers, SvelteKit `redirect(status, location)`, h3 and Nitro `sendRedirect(event, location)` (also from Nuxt's `#imports`), h3 2.x `redirect(location)` and the AdonisJS `response.redirect().toPath(location)` builder when `response` comes from a parameter typed as the AdonisJS `HttpContext` (destructured or `ctx.response`). SvelteKit and h3 redirect helpers are recognized through named and namespace imports. AdonisJS `toRoute(name)` takes a route name, not a URL, and is not a sink. Nuxt `navigateTo(url, { external: true })` is left out: it runs in pages and route middleware, where no request source is traced.

A query-only redirect is contextual when the rule traces the configured-origin check and the redirect formatter to the same target. Pass `--include-contextual` to see these findings.

Request data comes from Express, Fastify, Koa, Hono, NestJS, Next.js, Remix, tRPC, GraphQL resolver, Socket.IO, Elysia, hapi, Oak, SvelteKit, Nuxt/h3 and AdonisJS handlers. SvelteKit handlers count without a `RequestEvent` annotation only in server modules: the exported verb handlers (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`) and `fallback` in `+server` files, `load` in `+page.server` and `+layout.server` files, and each entry of `export const actions` in `+page.server` files. A `load` in a universal `+page.ts` or `+layout.ts` does not count yet. It also runs on the server during the first page render, so a `redirect()` there whose target comes from its `url` or `params` is a known gap: request sources are shared by every security rule, and counting universal loads would also report browser-only code for rules whose sinks such a load cannot reach. Nuxt's auto-imported h3 helpers, such as `getQuery`, `readBody`, `getRouterParam` and `readMultipartFormData`, count inside `defineEventHandler`, `eventHandler` or `defineCachedEventHandler` in files under `server/api/`, `server/routes/` or `server/middleware/`. Imports from `#imports` count the same way, and imports from `h3` or `nitropack` count anywhere; a helper of that name the project declares itself, or imports from any other module, does not count. AdonisJS counts through a parameter typed `HttpContext` from `@adonisjs/core/http` (`HttpContextContract` from `@ioc:Adonis/Core/HttpContext` in v5), or through a destructured `{ request }` or `{ params }` first parameter of a class method under `app/controllers/` when that parameter has no type annotation or is typed `any`. `request.only([...])` is an explicit field pick, so its result is request text but not the whole body. `readValidatedBody`, `getValidatedQuery` and Adonis `request.validateUsing` are not supported as sources yet: their results still hold request data, but they are not traced.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "open-redirect": "off" }
}
```

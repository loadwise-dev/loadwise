---
id: request-number-unvalidated
title: request-number-unvalidated
description: "A number parsed from request input reaches a query or calculation with no NaN or range check."
checker: reliability
group: "Source rules"
impact: medium
fixable: inline
---

## What it flags

`Number`, `parseInt`, `parseFloat` or unary `+` of raw request input reaches a query, `slice`/`limit`/`skip`/`take`, an index or kept arithmetic with no NaN or range check. Schema-validated values, Nest DTOs and pipes are skipped.

Request input read: Express and Fastify `req.query`/`body`/`params`, Nest `@Query`/`@Body`/`@Param`, tRPC `input`, Koa `ctx.query`, `ctx.params` and `ctx.request.body`/`query`, Hono `c.req.query()`, `param()`, `queries()`, `json()`, `formData()` and `parseBody()`, Web `Request` handlers (Next.js route handlers, SvelteKit, Remix) `url.searchParams`, `request.nextUrl`, the unshadowed `new URL(request.url)` constructor, `request.formData()`, `request.json()` and `params`, h3 `getQuery`, `getRouterParam(s)`, `readBody` and `readFormData`, and AdonisJS `request.input()`, `qs()`, `all()`, `param()`, `body()`, `only()` and `params`, including from destructured parameters. Validated reads stay quiet: Hono `c.req.valid()`, h3 `getValidatedQuery`/`readValidatedBody` and Adonis `request.validateUsing()`.

Request handlers recognized: Express and Fastify routes and hooks, NestJS route methods, Hono, Next.js route handlers, Pages API routes and server actions, tRPC resolvers, inline and local callbacks registered on a proven Koa app or router that use `ctx` (`ctx.request`, `ctx.query`, `ctx.params`, `ctx.body =`, `ctx.response.body =`, `ctx.throw()`), SvelteKit `+server`, `+page.server` and `+layout.server` exports and form actions, Remix and React Router framework-mode `loader`/`action` (generated route types, or files under `app/routes/` with an adapter import or a return through React Router's imported `data()`), Nuxt and h3 `defineEventHandler`, `eventHandler` and `defineCachedEventHandler` (imported, or auto-imported under `server/api`, `server/routes` or `server/middleware`), and public AdonisJS controller methods under `app/controllers/` with a context import or destructured context fields. AdonisJS route callbacks also count: an inline function passed after a string-literal path to `get`, `post`, `put`, `patch`, `delete`, `any`, `head`, `options` or `route`, when its first parameter is typed as the AdonisJS `HttpContext` (or `HttpContextContract`), or when the router is a value import from `@adonisjs/core/services/router`, `@adonisjs/http-server` or `@ioc:Adonis/Core/Route` and the first parameter destructures `request`, `response` or `params` or, left untyped, reads `.request`, `.response` or `.params` from it in the callback's own body. AdonisJS detection uses the controller path or the route registration and the context signature; route methods are matched by name, and a callback passed to an AdonisJS route by reference is not recognized. Inline or local callbacks work with the h3 factories, including the object form `defineEventHandler({ handler })`. Cross-module callbacks are outside these patterns.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Fix (review): a 400 guard after the declaration.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "request-number-unvalidated": "off" }
}
```

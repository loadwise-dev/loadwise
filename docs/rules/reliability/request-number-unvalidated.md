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

Request handlers recognized: Express and Fastify routes and hooks, NestJS route methods, Hono, Next.js route handlers, Pages API routes and server actions, tRPC resolvers, Koa route callbacks (inline or passed as a local function to a proven Koa router) that use `ctx` (`ctx.request`, `ctx.body =`, `ctx.response.body =`, `ctx.throw()`), SvelteKit `+server`, `+page.server` and `+layout.server` exports and form actions, Remix and React Router framework-mode `loader`/`action` (framework adapters or generated route types, or a loader/action in `app/routes/` returning React Router's imported `data()`), Nuxt and h3 `defineEventHandler`/`eventHandler` (imported, or auto-imported under `server/api`, `server/routes` or `server/middleware`), and public AdonisJS controller methods under `app/controllers/` with a context import or destructured context fields. Koa callbacks declared in another module and h3's object form `defineEventHandler({ handler })` are outside these patterns.

## How to review or fix

Fix (review): a 400 guard after the declaration.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "request-number-unvalidated": "off" }
}
```

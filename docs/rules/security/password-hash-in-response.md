---
id: password-hash-in-response
title: password-hash-in-response
description: "A response returns a user record that still holds its password hash."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A request handler sends a user record read without a field selection, so its password hash reaches the client. Select or omit the field, or hide it on the model with `select: false`. `@Exclude()` hides it only when the response goes through a class-transformer conversion (`instanceToPlain` or `ClassSerializerInterceptor`); an instance sent directly as JSON still includes the hash.

Request handlers recognized: Express and Fastify routes and hooks, NestJS route methods, Hono, Next.js route handlers, Pages API routes and server actions, tRPC resolvers, Koa route callbacks that use `ctx` (`ctx.request`, `ctx.body =`, `ctx.throw()`), SvelteKit `+server`, `+page.server` and `+layout.server` exports and form actions, Remix and React Router framework-mode `loader`/`action` (the module imports `@remix-run/*`, `@react-router/*` or `./+types/*`), Nuxt and h3 `defineEventHandler`/`eventHandler` (imported, or auto-imported under `server/api`, `server/routes` or `server/middleware`), and public AdonisJS controller methods under `app/controllers/`. Not recognized: Koa middleware declared apart from its registration, h3's object form `defineEventHandler({ handler })`, and React Router data-mode loaders, which run in the browser. A Koa handler answers through `ctx.body =`, so a value it only returns is not sent.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "password-hash-in-response": "off" }
}
```

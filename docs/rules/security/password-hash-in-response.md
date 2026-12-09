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

Request handlers recognized: Express and Fastify routes and hooks, NestJS route methods, Hono, Next.js route handlers, Pages API routes and server actions, tRPC resolvers, inline and local callbacks registered on a proven Koa app or router that use `ctx` (`ctx.request`, `ctx.query`, `ctx.params`, `ctx.body =`, `ctx.response.body =`, `ctx.throw()`), SvelteKit `+server`, `+page.server` and `+layout.server` exports and form actions, Remix and React Router framework-mode `loader`/`action` (generated route types, or files under `app/routes/` with an adapter import or a return through React Router's imported `data()`), Nuxt and h3 `defineEventHandler`, `eventHandler` and `defineCachedEventHandler` (imported, or auto-imported under `server/api`, `server/routes` or `server/middleware`), and public AdonisJS controller methods under `app/controllers/` with a context import or destructured context fields. AdonisJS detection uses the controller path and context signature. Inline or local callbacks work with the h3 factories, including the object form `defineEventHandler({ handler })`. Cross-module callbacks are outside these patterns. Koa sends through `ctx.body =` or `ctx.response.body =`. An imported SvelteKit or Remix `json()` or React Router `data()` wrapper counts when its result reaches the response, and so do h3's `send(event, data)` and an AdonisJS controller's `response.ok()`, `created()` or `accepted()` senders; a sender in a nested closure counts only when the call runs in the handler's own body.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "password-hash-in-response": "off" }
}
```

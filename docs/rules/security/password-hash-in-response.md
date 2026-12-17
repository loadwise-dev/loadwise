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

Request handlers recognized: Express and Fastify routes and hooks, NestJS route methods, Hono, Next.js route handlers, Pages API routes and server actions, tRPC resolvers, inline and local callbacks registered on a proven Koa app or router that use `ctx` (`ctx.request`, `ctx.query`, `ctx.params`, `ctx.body =`, `ctx.response.body =`, `ctx.throw()`), SvelteKit `+server`, `+page.server` and `+layout.server` exports and form actions, Remix and React Router framework-mode `loader`/`action` (generated route types, or files under `app/routes/` with an adapter import or a return through React Router's imported `data()`), Nuxt and h3 `defineEventHandler`, `eventHandler` and `defineCachedEventHandler` (imported, or auto-imported under `server/api`, `server/routes` or `server/middleware`), and public AdonisJS controller methods under `app/controllers/` with a context import or destructured context fields. AdonisJS route callbacks also count: an inline function passed after a string-literal path to `get`, `post`, `put`, `patch`, `delete`, `any`, `head`, `options` or `route`, when its first parameter is typed as the AdonisJS `HttpContext` (or `HttpContextContract`), or when the router is a value import from `@adonisjs/core/services/router`, `@adonisjs/http-server` or `@ioc:Adonis/Core/Route` and the first parameter destructures `request`, `response` or `params` or, left untyped, reads `.request`, `.response` or `.params` from it in the callback's own body. AdonisJS detection uses the controller path or the route registration and the context signature; route methods are matched by name, and a callback passed to an AdonisJS route by reference is not recognized. Inline or local callbacks work with the h3 factories, including the object form `defineEventHandler({ handler })`. Cross-module callbacks are outside these patterns. Koa sends through `ctx.body =` or `ctx.response.body =`. An imported SvelteKit or Remix `json()` or React Router `data()` wrapper counts when its result reaches the response, and so do h3's `send(event, data)` and the `response.ok()`, `created()` or `accepted()` senders in an AdonisJS controller action or route callback; a sender in a nested closure counts only when the call runs in the handler's own body.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "password-hash-in-response": "off" }
}
```

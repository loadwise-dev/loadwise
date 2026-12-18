---
id: whole-payload-in-memory
title: whole-payload-in-memory
description: "An operation loads an entire file, stream, or response into memory."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A handler reads a request-chosen path with `fs.readFile`, or a download or stream is buffered whole only to be written out.

The path counts as request-chosen when it uses a handler parameter or a local computed from one, including `request`, `url` and `params` destructured from a SvelteKit event, Remix loader arguments or an AdonisJS context. A Koa context counts through its request members (`ctx.query`, `ctx.params`, `ctx.request`, headers and URL fields); `ctx.state`, `ctx.app` and the response are server-side, so a path read through them is not request-chosen. Request handlers recognized: Express and Fastify routes and hooks, NestJS route methods, Hono, Next.js route handlers, Pages API routes and server actions, tRPC resolvers, inline and local callbacks registered on a proven Koa app or router that use `ctx` (`ctx.request`, `ctx.query`, `ctx.params`, `ctx.body =`, `ctx.response.body =`, `ctx.throw()`), SvelteKit `+server`, `+page.server` and `+layout.server` exports and form actions, Remix and React Router framework-mode `loader`/`action` (generated route types, or files under `app/routes/` with an adapter import or a return through React Router's imported `data()`), Nuxt and h3 `defineEventHandler`, `eventHandler` and `defineCachedEventHandler` (imported, or auto-imported under `server/api`, `server/routes` or `server/middleware`), and public AdonisJS controller methods under `app/controllers/` with a context import or destructured context fields. AdonisJS route callbacks also count: an inline function passed after a string-literal path to `get`, `post`, `put`, `patch`, `delete`, `any`, `head`, `options` or `route`, when its first parameter is typed as the AdonisJS `HttpContext` (or `HttpContextContract`), or when the router is a value import from `@adonisjs/core/services/router`, `@adonisjs/http-server` or `@ioc:Adonis/Core/Route` and the first parameter destructures `request`, `response` or `params` or, left untyped, reads `.request`, `.response` or `.params` from it in the callback's own body. AdonisJS detection uses the controller path or the route registration and the context signature; route methods are matched by name, and a callback passed to an AdonisJS route by reference is not recognized. Inline or local callbacks work with the h3 factories, including the object form `defineEventHandler({ handler })`. Cross-module callbacks are outside these patterns.

Downloads covered: a fetch `Response` read with `arrayBuffer()`, `blob()` or `text()`; axios with `responseType: 'arraybuffer'` whose `data` is only written out; got's `.buffer()` and `responseType: 'buffer'` whose `body` is only written out; undici `request` bodies read with `arrayBuffer()`, `blob()`, `bytes()` or `text()`; and ky's `arrayBuffer()`, `blob()`, `bytes()` and `text()`, on the call or on the awaited response, also called with static brackets (`ky(url)['arrayBuffer']()`). A `text()` body counts only when it goes to a file or stream. The axios and got checks follow the response through `(await call).data`, a `const` holding it or a destructured `data`/`body`; a response passed anywhere else stays quiet. ky instances from `ky.create()`/`ky.extend()` and superagent (which buffers through its own parsers) are left out.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Stream it with `pipeline`. The `Response` check needs fetch types.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "whole-payload-in-memory": "off" }
}
```

---
id: heavy-media-in-request-handler
title: heavy-media-in-request-handler
description: "Heavy image (sharp) or PDF rendering runs directly inside an HTTP request handler."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

`sharp` image processing, Puppeteer `page.pdf()` or `html-pdf` rendering runs inside a request handler.

Request handlers recognized: Express and Fastify routes and hooks, NestJS route methods, Hono, Next.js route handlers, Pages API routes and server actions, tRPC resolvers, Koa route callbacks (inline or passed as a local function to a proven Koa router) that use `ctx` (`ctx.request`, `ctx.body =`, `ctx.response.body =`, `ctx.throw()`), SvelteKit `+server`, `+page.server` and `+layout.server` exports and form actions, Remix and React Router framework-mode `loader`/`action` (framework adapters or generated route types, or a loader/action in `app/routes/` returning React Router's imported `data()`), Nuxt and h3 `defineEventHandler`/`eventHandler` (imported, or auto-imported under `server/api`, `server/routes` or `server/middleware`), and public AdonisJS controller methods under `app/controllers/` with a context import or destructured context fields. Koa callbacks declared in another module and h3's object form `defineEventHandler({ handler })` are outside these patterns.

## How to review or fix

Move it to a job queue or worker thread. Contextual, because offloading changes the API.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "heavy-media-in-request-handler": "off" }
}
```

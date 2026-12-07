---
id: mass-assignment
title: mass-assignment
description: "An unfiltered request body reaches a persistence operation."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

The whole request body reaches a Prisma, TypeORM, Mongoose or Sequelize write. Decorated DTO classes, schema parses and explicit field picks are clean.

Request data comes from Express, Fastify, Koa, Hono, NestJS, Next.js, Remix, tRPC, GraphQL resolver, Socket.IO, Elysia, hapi, Oak, SvelteKit, Nuxt/h3 and AdonisJS handlers. SvelteKit handlers count without a `RequestEvent` annotation when they are exported from a `+server`, `+page.server` or `+layout.server` module: the verb handlers and `fallback`, `load`, and each entry of `export const actions`. A `load` in a universal `+page.ts` does not count: it is also bundled for the browser, so it cannot use server-only modules such as `fs`. Nuxt's auto-imported h3 helpers, such as `getQuery`, `readBody`, `getRouterParam` and `readMultipartFormData`, count inside `defineEventHandler`, `eventHandler` or `defineCachedEventHandler` in files under `server/api/`, `server/routes/` or `server/middleware/`. Imports from `#imports` count the same way, and imports from `h3` or `nitropack` count anywhere; a helper of that name the project declares itself, or imports from any other module, does not count. AdonisJS counts through an `HttpContext` parameter (`HttpContextContract` in v5), or through a destructured `{ request }` or `{ params }` first parameter of a class method under `app/controllers/` when that parameter has no type annotation or is typed `any`. `request.only([...])` is an explicit field pick, so its result is request text but not the whole body. `readValidatedBody`, `getValidatedQuery` and Adonis `request.validateUsing` run a validator and are not treated as request data.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mass-assignment": "off" }
}
```

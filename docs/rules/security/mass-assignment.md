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

Request data comes from Express, Fastify, Koa, Hono, NestJS, Next.js, Remix, tRPC, GraphQL resolver, Socket.IO, Elysia, hapi, Oak, SvelteKit, Nuxt/h3 and AdonisJS handlers. SvelteKit handlers count without a `RequestEvent` annotation when they are exported from a `+server`, `+page.server` or `+layout.server` module: the verb handlers and `fallback`, `load`, and each entry of `export const actions`. A `load` in a universal `+page.ts` also runs in the browser and does not count. Nuxt's auto-imported h3 helpers, such as `getQuery`, `readBody`, `getRouterParam` and `readMultipartFormData`, count inside `defineEventHandler`, `eventHandler` or `defineCachedEventHandler` in files under `server/api/`, `server/routes/` or `server/middleware/`, unless the project declares or imports a helper of that name from somewhere other than h3. AdonisJS counts through an `HttpContext` parameter (`HttpContextContract` in v5), or through a destructured `{ request }` or `{ params }` in a class method under `app/controllers/`. `readValidatedBody`, `getValidatedQuery` and Adonis `request.validateUsing` run a validator and are not treated as request data.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mass-assignment": "off" }
}
```

---
id: webhook-missing-idempotency-check
title: webhook-missing-idempotency-check
description: "A webhook route inserts rows without visible atomic deduplication by event ID."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

A webhook route inserts rows without visible atomic deduplication by event ID.

A route is a webhook when its path contains `webhook`. The rule looks at the handler's own body for an insert (`create`, `insert`, `insertMany`, `bulkCreate` and similar, or raw `INSERT` SQL) through Mongoose, Sequelize, TypeORM, Drizzle, MongoDB, Prisma, Knex, pg, mysql2 or AdonisJS Lucid, with no prior atomic claim on the event id. A lookup before the insert does not count, since concurrent deliveries can both pass it. It recognizes these handlers:

- **Express, Fastify, Hono and Koa Router**: `app.post('/webhooks/...', handler)` on a typed router.
- **NestJS**: a `@Post()` method of a `@Controller()` class, both imported from `@nestjs/common`, when the joined controller and method path names a webhook.
- **Next.js**: `POST` exported from `app/**/webhook*/**/route.ts`, and the default export of a `pages/api` webhook route.
- **Remix and React Router**: `action` exported from an `app/routes` webhook module.
- **SvelteKit**: `POST` exported from a webhook `src/routes/**/+server.ts`.
- **Nuxt and Nitro**: the `defineEventHandler` default export of a `server/api` or `server/routes` webhook file with no method suffix or a `.post` suffix.
- **AdonisJS**: `router.post('/webhooks/...', handler)`, inline or as a `[Controller, 'method']` tuple (a direct class or the lazy `() => import(...)` form). A controller action in another file is reported at the route line.

A literal prefix can also make the effective route a webhook:

- **Express** follows direct `app.use('/webhooks', router)` mounts of a known `express.Router()` instance and its top-level POST registrations. Router imports, literal mount arrays, route path arrays, and direct variable initializers are recognized. It checks earlier middleware and literal arrays of callbacks, including unchanged methods on local object literals. The finding points to the mount.
- **NestJS** follows literal `RouterModule.register([...])` entries inside `@Module` imports, including namespace imports and nested child entries. Only controllers listed by the registered module qualify, including a local controller-list constant with no other references. The last literal route for a repeated module determines its prefix within one registration. The finding points to the registration.
- **AdonisJS** follows chained literal `.prefix()` calls on groups that directly enclose a POST registration on the same router, including nested groups and repeated prefixes applied in reverse call order.

Left out:

- Prefixes supplied at runtime, indirect router factories, and chained Express mounts.
- Inserts made by a helper the handler calls: the rule reads the handler's own body only.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "webhook-missing-idempotency-check": "off" }
}
```

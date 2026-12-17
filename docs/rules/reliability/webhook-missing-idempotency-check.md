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

A route is a webhook when its path contains `webhook`. The rule looks at the handler's own body for an insert (`create`, `insert`, `insertMany`, `bulkCreate` and similar, Lucid's look-up-then-insert `firstOrCreate` and `updateOrCreate`, or raw `INSERT` SQL, including Lucid `rawQuery`) through Mongoose, Sequelize, TypeORM, Drizzle, MongoDB, Prisma, Knex, pg, mysql2 or AdonisJS Lucid, with no prior atomic claim on the event id. A lookup before the insert does not count, since concurrent deliveries can both pass it. It recognizes these handlers:

- **Express, Fastify, Hono and Koa Router**: `app.post('/webhooks/...', handler)` on a typed router.
- **NestJS**: a `@Post()` method of a `@Controller()` class, both imported from `@nestjs/common`, when the joined controller and method path names a webhook. A path may be a string, an array of paths (`@Controller(['webhooks', 'hooks'])`, `{ path: [...] }`), a constant holding either, or an expression whose type is a string literal; the method is reported when any joined path names a webhook.
- **Next.js**: `POST` exported from `app/**/webhook*/**/route.ts`, and the default export of a `pages/api` webhook route. App Router private folders are skipped. `(group)` folders are not part of the path.
- **Remix and React Router**: `action` exported from an `app/routes` webhook module. Pathless `_layout` segments are not part of the path.
- **SvelteKit**: `POST` exported from a webhook `src/routes/**/+server.ts`. `(group)` folders are not part of the path; a segment with a leading underscore, such as `_webhooks`, is.
- **Nuxt and Nitro**: the `defineEventHandler` or `eventHandler` default export of a `server/api` or `server/routes` webhook file with no method suffix or a `.post` suffix. The handler can be a function or `{ handler }` (a named or quoted property, shorthand or method). A runtime local function with the same name as the Nuxt factory stays quiet. The rule recognizes Nuxt auto-imports and imports from `h3`, `nitropack`, `nitropack/runtime` and `#imports`, including aliases.
- **AdonisJS**: `router.post('/webhooks/...', handler)`, inline or as a `[Controller, 'method']` tuple (a direct class or the lazy `() => import(...)` form). A controller action in another file is reported at the route line.

A literal prefix can also make the effective route a webhook:

- **Express** follows direct `app.use('/webhooks', router)` mounts of a known `express.Router()` instance and its top-level POST registrations. Router imports, literal mount arrays, route path arrays, direct variable initializers and chained `router.route('/path').post(...)` registrations are recognized. It checks earlier middleware and literal arrays of callbacks, including unchanged methods on local object literals; a callback after one that cannot receive `next` is off the delivery path. The finding points to the mount, or to the chained route registration.
- **NestJS** follows literal `RouterModule.register([...])` entries inside `@Module` imports, including namespace imports and nested child entries. Only controllers listed by the registered module qualify, including a local controller-list constant with no other references. A dynamic-module call (`FeatureModule.forRoot()`) loads the module its statically visible returned object names, not the class the static method belongs to, and controllers that object lists also qualify; an unresolved return supplies nothing. The last literal route for a repeated module determines its prefix within one registration. The finding points to the registration.
- **AdonisJS** follows chained literal `.prefix()` calls on groups that directly enclose a POST registration on the same router, including nested groups and repeated prefixes applied in reverse call order.

File-routed handlers may be declared in the route file, exported by name (`export { receive as POST }`), imported and exported again (`export const POST = receive`), or re-exported (`export { receive as POST } from './stripe'`). A handler from another module is reported at the export line of the route file.

Left out:

- Prefixes supplied at runtime, indirect router factories, and chained Express mounts.
- Inserts made by a helper the handler calls: the rule reads the handler's own body only.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "webhook-missing-idempotency-check": "off" }
}
```

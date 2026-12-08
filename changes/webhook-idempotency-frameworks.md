---
section: Changed
---

Reliability rule `webhook-missing-idempotency-check` now also checks NestJS `@Post()` controller methods, Next.js webhook route handlers and pages API routes, Remix and React Router webhook actions, SvelteKit `+server.ts` webhook endpoints, Nuxt `server/api` webhook event handlers, and AdonisJS webhook routes, including `[Controller, 'method']` tuples, whose inserts it reports at the route line. AdonisJS Lucid inserts now count as database inserts. Performance rule `sequential-http-in-loop` now also reports superagent requests awaited one at a time in a loop.

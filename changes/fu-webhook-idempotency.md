---
section: Changed
---

Reliability rule `webhook-missing-idempotency-check` now keeps a leading-underscore segment such as SvelteKit's `_webhooks` in the route path (only Remix drops it as a pathless layout), reads NestJS array and constant decorator paths and reports when any joined path names a webhook, follows file-route handlers exported by name, imported, or re-exported from another module (reported at the route file's export line), follows Nuxt `{ handler }` shorthand and method handlers and renamed `defineEventHandler` imports from supported Nuxt and Nitro modules, and counts AdonisJS Lucid `firstOrCreate`, `updateOrCreate` and raw `rawQuery('INSERT ...')` as inserts. Reliability rule `payment-missing-idempotency-key` now also reports raw `fetch` and `axios` POSTs to Stripe's money-moving REST endpoints with no `Idempotency-Key` in the call options.

The Stripe REST rule follows constant URL aliases, reads literal Fetch header tuples, and recognizes explicitly omitted Axios header values. It also surfaces an immediately preceding Axios interceptor that unconditionally deletes the key. The webhook rule reads quoted and shorthand option keys and distinguishes local runtime wrappers from Nuxt factories.

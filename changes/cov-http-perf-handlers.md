---
section: Changed
---

The rules that only apply inside a request handler (`unbounded-list-query`, `request-number-unvalidated`, `whole-payload-in-memory`, `heavy-media-in-request-handler`, `password-hash-in-response`, `floating-promise` and the other per-request performance rules) now also recognize Koa route callbacks that use `ctx`, SvelteKit `+server`/`+page.server`/`+layout.server` exports and form actions, Remix and React Router framework-mode `loader`/`action`, Nuxt and h3 `defineEventHandler`, and public AdonisJS controller methods. Koa's `ctx.body =`, SvelteKit and Remix `json()` and React Router `data()` count as sending the response. `request-number-unvalidated` now reads Koa `ctx.query`/`ctx.params`/`ctx.request.body`, Hono `c.req.query()`/`param()`/`json()`, `searchParams.get()`, `formData().get()`, h3 `getQuery`/`getRouterParam`, and Adonis `request.input()`/`qs()`, and skips their validated forms (`c.req.valid()`, `getValidatedQuery`, `request.validateUsing()`).

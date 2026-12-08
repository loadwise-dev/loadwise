---
section: Changed
---

Security rules `error-stack-in-response` and `database-error-in-response` now also check Hono `c.json`/`c.text`/`c.html`/`c.body` in route and `app.onError` handlers, SvelteKit `json` and `error`, Remix and React Router `json` and `data`, objects returned from h3/Nitro/Nuxt `defineEventHandler` handlers, h3 `createError` (the stack and a whole error in `data` only), and values returned from `'use server'` actions. `error-stack-in-response` also reports Apollo `includeStacktraceInErrorResponses: true` and stacks returned from `formatError`, Mercurius `errorFormatter` and express-graphql `customFormatErrorFn`; `database-error-in-response` reports GraphQL Yoga `maskedErrors: false` as contextual when the project depends on a database driver.

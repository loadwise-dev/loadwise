---
section: Changed
---

Rules `express-missing-helmet` and `express-missing-compression` now also report Fastify, Koa and Hono (`serve()` from `@hono/node-server`) servers, and NestJS on the Fastify adapter, started with no security headers or compression middleware in the project; `express-missing-compression` also covers NestJS on Express. `express-cookie-auth-missing-csrf` now reports Koa, Hono and NestJS state-changing routes whose handler reads the cookie session identity or a credential cookie when the project shows no CSRF defence.

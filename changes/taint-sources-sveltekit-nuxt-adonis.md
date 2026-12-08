---
section: Changed
---

The request-data sources of the security taint rules (such as `path-traversal`, `ssrf-request-url`, `open-redirect` and `mass-assignment`) now cover SvelteKit handlers without a `RequestEvent` annotation in `+server`, `+page.server` and `+layout.server` modules, Nuxt's auto-imported h3 helpers such as `getQuery` and `readBody` inside event handlers under `server/api/`, `server/routes/` and `server/middleware/`, and AdonisJS `HttpContext` parameters and `app/controllers/` actions. Universal `+page.ts` loads, helpers the project declares itself and validated readers such as `readValidatedBody` stay quiet.

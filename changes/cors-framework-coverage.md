---
section: Changed
---

`cors-credentials-any-origin` now checks `hono/cors` origin callbacks that echo the request origin, h3 `handleCors`/`appendCorsHeaders` with an always-true origin, `@adonisjs/cors` `defineConfig` with origin `true`, `'*'` or an always-allow callback (credentials default to on there), and the request origin echoed with credentials in the headers of `new Response` and `Response.json`. `cors-origin-regex-unanchored` also checks h3 origin regexes.

---
section: Changed
---

Security rules `reflected-xss-response` and `open-redirect` now cover more server frameworks: `reflected-xss-response` reports request data in markup sent by Hono `c.html`, a Web `Response` declared `text/html`, h3 `send(event, html, 'text/html')` and a NestJS route with an HTML `@Header` (a string returned by an h3 handler or a NestJS route without `@Header` is contextual), and `open-redirect` reports SvelteKit `redirect(status, url)`, h3 `sendRedirect` and 2.x `redirect`, Next `permanentRedirect` and the AdonisJS `response.redirect().toPath(url)` builder.

---
section: Fixed
---

Security rule `webhook-body-without-verification` now follows a `const` copy of the request headers (`const headers = req.headers`, `const { headers } = req`) and signature header names held in a string `const`. Security rule `express-cookie-auth-missing-csrf` now recognises `__Host-` and `__Secure-` prefixed and `const`-named credential cookies, Hono `app.on()` and Koa Router `register()` routes, a namespace `hono/cookie` import, `const` copies of the session or cookie store and destructured session identity reads; it reads `koa-session`, the NestJS cookie middleware and `sameSite: 'strict'` from code only, so a comment naming them no longer changes the result. Reliability rule `http-call-without-timeout` no longer treats an `AbortController` and timer as covering a request that never receives the controller's signal.

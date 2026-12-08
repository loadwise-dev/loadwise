---
section: Fixed
---

Security rule `webhook-body-without-verification` now follows a `const` copy of the request headers (`const headers = req.headers`, `const { headers } = req`) and signature header names held in a string `const`. Security rule `express-cookie-auth-missing-csrf` now recognises `__Host-` and `__Secure-` prefixed and `const`-named credential cookies, Hono `app.on()` and Koa Router `register()` routes including `const` method arrays, a namespace `hono/cookie` import, `const` copies of the session or cookie store and destructured session identity reads. The `sameSite: 'strict'` defence is recognized from code. Reliability rule `http-call-without-timeout` checks each request's own timeout or signal options even when the enclosing function creates an `AbortController` or timer.

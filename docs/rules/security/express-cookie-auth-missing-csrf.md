---
id: express-cookie-auth-missing-csrf
title: express-cookie-auth-missing-csrf
description: "Cookie-based session or auth is paired with state-changing routes without CSRF protection or `sameSite: \"strict\"`."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

Cookie-based session or auth is paired with state-changing routes without CSRF protection or `sameSite: "strict"`.

A route that reads a cookie credential is a default-level finding when an app mounts its router after a cookie parser with no intervening middleware that could verify the request. A possible project verifier such as `app.use(requireSameOrigin)` keeps that finding contextual. A logger or another handler that only reads routing and identity fields leaves it at the default level. A project factory that returns recognized CSRF protection covers the matching routes and HTTP methods.

Express (`csurf`, `csrf-csrf`, `csrf-sync`, `lusca.csrf`) and Fastify (`@fastify/csrf-protection`) middleware chains are followed route by route. For Koa, Hono and NestJS a POST, PUT, PATCH or DELETE route (also Hono `app.on('POST', path, handler)` and Koa Router `router.register(path, ['POST'], handler)`, including method arrays stored in a `const`) is reported when its own handler reads the cookie session identity or a credential cookie and no project file shows a CSRF defence:

| Framework                         | Credential read in the handler                                                                                    | Also required                                                                                          |
| --------------------------------- | ----------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| Koa (`@koa/router`, `koa-router`) | `ctx.session.userId` (or `user`, `account`, `passport`); `ctx.cookies.get('session')`                             | `koa-session` or `koa-generic-session` in the project, for the session read                            |
| Hono                              | `getCookie(c, 'session')`, `getSignedCookie(c, secret, 'token')` from `hono/cookie` (named or namespace import)   | none                                                                                                   |
| NestJS                            | `@Session() session` then `session.userId`; `@Req() req` then `req.session.userId` or `req.cookies.refresh_token` | `cookie-parser`, `express-session`, `cookie-session` or a Fastify cookie/session plugin in the project |

The session and cookie stores may be read through a `const` copy (`const session = ctx.session`, `const { session } = ctx`, `const jar = req.cookies`), and the identity may be destructured (`const { userId } = ctx.session`). The quoted session or cookie package name can appear anywhere in project source, including a comment. A finding still requires a qualifying route and credential read.

A credential cookie is one named like `session`, `sid`, `token`, `jwt`, `access_token` or `refresh_token`, also with the `__Host-` or `__Secure-` prefix and also when the name is a string `const` (for Express and Fastify routes too). Any identifier or string in the project that mentions `csrf`, `xsrf` or `csurf` (for example `koa-csrf`, `csrf()` from `hono/csrf`, a `CsrfGuard`, an `X-CSRF-Token` header) or a `sameSite: 'strict'` property in code silences these three frameworks, since such a defence is often registered in another file. Evidence of a CSRF defence must appear in code. Handlers passed by reference and custom NestJS parameter decorators such as `@Cookies()` are not followed. Hono's `jwt({ cookie })` middleware is not followed either, since the cookie is read outside the route handler. AdonisJS is not checked: its Shield middleware turns CSRF protection on by default.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "express-cookie-auth-missing-csrf": "off" }
}
```

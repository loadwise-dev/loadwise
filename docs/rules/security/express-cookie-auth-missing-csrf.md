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

When the Express or Fastify session cookie visibly sets `sameSite: "lax"` and the route uses POST, PUT, PATCH or DELETE, the finding is contextual: browsers do not send a Lax cookie on those cross-site requests, so confirm that no same-site origin, such as another subdomain, is untrusted. A `none` value, a value the rule cannot read and a route whose method is not known keep the default finding, and `strict` still suppresses it.

A route that reads a cookie credential is a default-level finding when an app mounts its router after a cookie parser with no intervening middleware that could verify the request. A possible project verifier such as `app.use(requireSameOrigin)` keeps that finding contextual. A logger or another handler that only reads routing and identity fields leaves it at the default level. A project factory that returns recognized CSRF protection covers the matching routes and HTTP methods.

Express (`csurf`, `csrf-csrf`, `csrf-sync`, `lusca.csrf`) and Fastify (`@fastify/csrf-protection`) middleware chains are followed route by route. For Koa, Hono and NestJS a POST, PUT, PATCH or DELETE route (also Hono `app.on('POST', path, handler)` and Koa Router `router.register(path, ['POST'], handler)`, including method arrays stored in a `const`) is reported when its own handler reads the cookie session identity or a credential cookie and no project file shows a CSRF defence:

| Framework                         | Credential read in the handler                                                                                    | Also required                                                                                          |
| --------------------------------- | ----------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| Koa (`@koa/router`, `koa-router`) | `ctx.session.userId` (or `user`, `account`, `passport`); `ctx.cookies.get('session')`                             | `koa-session` or `koa-generic-session` in the project, for the session read                            |
| Hono                              | `getCookie(c, 'session')`, `getSignedCookie(c, secret, 'token')` from `hono/cookie` (named or namespace import)   | none                                                                                                   |
| NestJS                            | `@Session() session` then `session.userId`; `@Req() req` then `req.session.userId` or `req.cookies.refresh_token` | `cookie-parser`, `express-session`, `cookie-session` or a Fastify cookie/session plugin in the project |

The session and cookie stores may be read through a `const` copy (`const session = ctx.session`, `const { session } = ctx`, `const jar = req.cookies`), and the identity may be destructured (`const { userId } = ctx.session`). The quoted session or cookie package name can appear anywhere in project source, including a comment. A finding still requires a qualifying route and credential read.

A credential cookie is one named like `session`, `sid`, `token`, `jwt`, `access_token` or `refresh_token`, also with the `__Host-` or `__Secure-` prefix and also when the name is a string `const` (for Express and Fastify routes too). For NestJS, the checker follows a method or controller `@UseGuards` reference to an instance `canActivate` method that directly returns the result of `csrf-csrf` validation for the current HTTP request. A guard name alone does not establish protection. Custom guards and indirect validation can still produce findings. A route behind the `bearer` strategy, or behind `passport.authenticate(strategy, { session: false })` when every passport-jwt `jwtFromRequest` in the project reads only headers (`ExtractJwt.fromAuthHeaderAsBearerToken`, `fromAuthHeaderWithScheme` or `fromHeader`), is not reported for its session identity. An extractor that may read a cookie, or a `jwt` strategy whose extraction is not visible, keeps the finding, and a handler that reads `req.cookies` is still checked. An Express or Fastify finding is shown by default only when cookie or session middleware is recognized on the route, its app or a parent app. Handlers passed by reference and custom NestJS parameter decorators such as `@Cookies()` are not followed. Hono's `jwt({ cookie })` middleware is not followed either, since the cookie is read outside the route handler. AdonisJS is not checked: its Shield middleware turns CSRF protection on by default.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "express-cookie-auth-missing-csrf": "off" }
}
```

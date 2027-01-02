---
id: cookie-missing-security-flags
title: cookie-missing-security-flags
description: "A sensitive cookie is set without the expected security attributes."
checker: security
group: "Rules"
impact: high
fixable: inline
---

## What it flags

A session, token or auth cookie is set without `httpOnly`, or with `secure: false`. A missing `secure` or `sameSite` is contextual. Non-literal options are not judged.

Besides `res.cookie`, `reply.setCookie`, `ctx.cookies.set`, `cookie.serialize` and session middleware options, the rule reads `cookie.stringifySetCookie({ name, value, ... })` and hand-built `Set-Cookie` headers (`res.setHeader`, `res.set`, `res.header`, `res.append`, `ctx.set`, `res.writeHead`) whose cookie name and attributes are literal text, such as `res.setHeader('Set-Cookie', 'session=' + id + '; Path=/')`. A header whose attributes come partly from a variable is not judged.

Each framework is judged by its own defaults, so a flag the framework already sets is never reported as missing:

| Library                                                                                     | Calls read                                                                                                                                   | Set by default                                                                        |
| ------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------- |
| Express, Fastify (`@fastify/cookie`), `cookie`                                              | `res.cookie`, `reply.setCookie`, `serialize`, `stringifySetCookie`                                                                           | none                                                                                  |
| Koa                                                                                         | `ctx.cookies.set`                                                                                                                            | httpOnly                                                                              |
| Next.js                                                                                     | `cookies().set` from `next/headers` (awaited or not, positional or `{ name, value, ... }`), `NextResponse` `response.cookies.set`            | none                                                                                  |
| SvelteKit                                                                                   | `cookies.set` in `+server`, `+page.server`, `+layout.server` and `hooks.server` files, or on a `Cookies`/`RequestEvent` from `@sveltejs/kit` | httpOnly, secure and sameSite, so only an explicit `false` or `undefined` is reported |
| Hono                                                                                        | `setCookie` and `setSignedCookie` from `hono/cookie`                                                                                         | none; a `prefix` of `secure` or `host` forces secure                                  |
| h3 / Nuxt                                                                                   | `setCookie` from `h3`, or auto-imported in Nuxt `server/api`, `server/routes` and `server/middleware` files that do not declare it           | none                                                                                  |
| Remix / React Router                                                                        | `createCookie` and the `cookie` options of `createCookieSessionStorage` and the other `create*SessionStorage` factories                      | sameSite (`lax`)                                                                      |
| express-session, cookie-session, `@fastify/session`, `@fastify/secure-session`, koa-session | session middleware options                                                                                                                   | httpOnly                                                                              |

A `.cookies.set` call is read with Koa's defaults unless an import, a type annotation or the file route proves it belongs to Next.js or SvelteKit. `NextRequest` `request.cookies.set` is not reported: it changes the request forwarded to the route and never reaches the browser.

Not covered: Adonis (`response.cookie` reads `config/app.ts`, which sets httpOnly, `sameSite: 'lax'` and secure in production), and cookie helpers reached through a namespace import such as `import * as cookie from 'hono/cookie'`.

By default only one proven form shows: `res.cookie(name, value)` with no options on an Express response, where the cookie is named as a session or token and the value is made at run time. Status markers such as `session_status`, anti-forgery tokens, and guest or cart tokens stay hidden. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. This response cookie carries a credential and is set with no options, so page scripts can read it and browsers may send it over plain HTTP. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "cookie-missing-security-flags": "off" }
}
```

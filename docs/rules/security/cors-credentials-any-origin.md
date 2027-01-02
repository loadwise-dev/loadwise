---
id: cors-credentials-any-origin
title: cors-credentials-any-origin
description: "A credentialed CORS response allows arbitrary origins."
checker: security
group: "Rules"
impact: high
fixable: inline
---

## What it flags

CORS options allow credentials with origin `*`, `true`, a match-everything regex or a callback that always accepts. Listed or configured origins are clean.

Libraries checked:

- `cors`, `@koa/cors`, `@fastify/cors`, Nest `enableCors` and `cors:` options (Nest, Apollo, Yoga, socket.io): origin `*`, `true`, a match-everything regex or a callback that always accepts.
- `hono/cors`: an `origin` callback that returns the request origin it was given. A literal `'*'` is clean: Hono sends `*` itself, which browsers refuse to combine with credentials.
- h3 `handleCors`, `appendCorsHeaders` and `appendCorsPreflightHeaders`: an `origin` callback that always returns `true`. A literal `'*'` is clean for the same reason as Hono.
- `@adonisjs/cors` `defineConfig`: origin `true`, `'*'`, or a callback that returns `true`, `'*'` or the request origin. AdonisJS echoes the request origin for `'*'` when credentials are on, and `credentials` defaults to `true`, so only `credentials: false` or `enabled: false` keeps it quiet.
- A manual echo of the request's `Origin` header with credentials allowed: `res.setHeader`/`header`/`set`/`append` in the same function, or both headers in the `headers` object of `new Response(body, init)` and `Response.json(body, init)` (Next.js route handlers, SvelteKit, Remix, Hono, Bun, Deno). An allowlist check before the echo keeps it quiet.

Left out: Nuxt and Nitro auto-imported h3 helpers (no import to prove they are h3's), `new Headers(...)` objects and `setHeaders(...)` in SvelteKit, whose values are not followed.

An explicit `process.env.NODE_ENV === 'development'` check, written in the condition or in a local `const` flag such as `const isDev = process.env.NODE_ENV === 'development'`, can establish that a policy is for development. The rule still reports policies that can run when `NODE_ENV` is unset or unknown.

This rule is hidden by default except when Loadwise confirms the following behavior. These CORS options accept every request origin and allow credentials, so browsers let any website read responses to requests that carry the visitor's cookies. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "cors-credentials-any-origin": "off" }
}
```

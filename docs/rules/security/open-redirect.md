---
id: open-redirect
title: open-redirect
description: "An HTTP redirect destination is controlled by request data."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

A redirect target whose site comes from request data. A fixed origin or an enforced relative-path check can keep the target on site. A Referer target is contextual.

Redirects are recognized in Express, Fastify, Koa, Hono and Node responses (`redirect`, `location`, a `Location` header), Web `Response.redirect`, Next `NextResponse.redirect`, `redirect` and `permanentRedirect` from `next/navigation`, Remix and React Router `redirect`, NestJS `@Redirect()` handlers, SvelteKit `redirect(status, location)`, h3 and Nitro `sendRedirect(event, location)` (also from Nuxt's `#imports`), h3 2.x `redirect(location)` and the AdonisJS `response.redirect().toPath(location)` builder when `response` comes from a parameter typed as the AdonisJS `HttpContext` (destructured or `ctx.response`). SvelteKit and h3 redirect helpers are recognized through named and namespace imports. AdonisJS `toRoute(name)` takes a route name, not a URL, and is not a sink. Nuxt `navigateTo(url, { external: true })` is left out: it runs in pages and route middleware, where no request source is traced.

A value appended after literal text that already reaches a path, query or fragment cannot choose the site: `https://app.example/` + value, `/login?next=` + value, or `${baseUrl}?next=` + value, whatever the base holds. A value appended directly to a runtime base (`${baseUrl}${value}`) is still reported. A target that starts with the request's own path (`req.path + '/'`) is reported at the default level unless the matched route begins with a literal segment, because `GET //evil.example/x` makes that path a protocol-relative URL.

A target read from the URL, a query or route parameter, or the body, with no check that clears it and no configured target predicate before it, is marked `confidence: "confirmed"`, because a link or cross-site form can choose it. A target from a header or cookie is still reported but not confirmed: a link can still reach it, for example through a `returnTo` cookie an earlier request stored from the query string.

A query-only redirect is contextual when the rule traces the configured-origin check and the redirect formatter to the same target. Pass `--all-findings` to see these findings.

Request data comes from Express, Fastify, Koa, Hono, NestJS, Next.js, Remix, tRPC, GraphQL resolver, Socket.IO, Elysia, hapi, Oak, SvelteKit, Nuxt/h3 and AdonisJS handlers. SvelteKit handlers count without a `RequestEvent` annotation only in server modules: the exported verb handlers (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`) and `fallback` in `+server` files, `load` in `+page.server` and `+layout.server` files, and each entry of `export const actions` in `+page.server` files. A value export such as `export { handle as GET }` counts like the `export` keyword. An `actions` entry may name a function declared elsewhere in the module, including through TypeScript expression wrappers. The rule traces `url.href`. It leaves out `url.origin` and `url.host` because their source depends on the deployment's origin and proxy settings. A `load` in a universal `+page.ts` or `+layout.ts` also counts for this rule (and `ssrf-request-url`), because it runs on the server during the first page render: its `params` and `url` are request data. Other rules leave it out, since it is also bundled for the browser and cannot reach their server-only sinks. Nuxt's auto-imported h3 helpers, such as `getQuery`, `readBody`, `getRouterParam` and `readMultipartFormData`, count inside `defineEventHandler`, `eventHandler` or `defineCachedEventHandler`, or inside a function of the same file passed to one by name, including through TypeScript expression wrappers, in files under `server/api/`, `server/routes/` or `server/middleware/`. Imports from `#imports` count the same way, and imports from `h3` or `nitropack` count anywhere, also through a namespace import such as `h3.getQuery(event)`; `getRequestURL(event)` is request data for its path, query and `href`, not its `origin` or `host`; a helper of that name the project declares itself, or imports from any other module, does not count. AdonisJS counts through a parameter typed `HttpContext` from `@adonisjs/core/http` (`HttpContextContract` from `@ioc:Adonis/Core/HttpContext` in v5), or through a destructured `{ request }` or `{ params }` first parameter of a class method under `app/controllers/` when that parameter has no type annotation or is typed `any`. `request.only([...])` is an explicit field pick, so its result is request text but not the whole body. `readValidatedBody`, `getValidatedQuery` and Adonis `request.validateUsing` are not supported as sources yet: their results still hold request data, but they are not traced.

The rule also traces a whole URL object returned by h3's `getRequestURL(event)` when it is used as a destination, directly or through a local alias. Individual properties use the existing field rules. Host and origin depend on how the server and any trusted proxy derive the incoming request URL. An unconditional assignment of a complete HTTP(S) literal to a local alias's `href` fixes the destination before use. A host-only assignment can preserve the original port. [h3 request utilities](https://v1.h3.dev/utils/request) · [H3 migration guide](https://h3.dev/migration)

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "open-redirect": "off" }
}
```

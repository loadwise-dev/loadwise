---
id: ssrf-request-url
title: ssrf-request-url
description: "Request data controls the destination of a server-side network request."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

An outgoing HTTP request whose URL or host comes from request data. A fixed origin with a request path, an enforced exact host allowlist on the parsed URL, or an SSRF-filtering agent is quiet.

A value appended after a literal `?` or `#` lands in the query or fragment, so it cannot choose the host either, even after a runtime base such as `${baseUrl}?q=` + value.

A host from the URL, a query or route parameter, or the body, with no check that clears it, is marked `confidence: "confirmed"`. A host from a header or cookie is still reported, since the caller sets those too, but is not confirmed: a proxy in front of the app often rewrites them. Neither is the raw request target (`req.url`), which is a path unless the client sends an absolute-form request line.

A ternary over a literal allowlist is also quiet, such as `HOSTS.includes(host) ? host : 'api.example.com'` or the negated form `!HOSTS.includes(host) ? 'api.example.com' : host`. `includes` and `has` are matched by name. `HOSTS` must be a non-empty array literal of strings, or `new Set([...])` of one, written inline or held in a `const`. The returned branch must repeat the checked expression exactly. The other branch is still traced, so a fallback from request data is reported.

A `URL` built from request data is also quiet when it is a `const` created with `new URL(...)` and its origin is overwritten before the request. Plain `=` assignments, written as `url.host` or `url['host']`, must set `protocol` and either `host` or both `hostname` and `port` to values that do not come from request data. Each assignment must be its own statement in the same block as the declaration, between the declaration and the request. The request can pass the variable itself, its `href`, `toString()` or `String(url)`. It can also pass a named options object, as in `axios.request(options)`, whose `url` field is one of those. That object must not set `baseURL`, `prefixUrl`, `origin`, `hostname` or `host`.

The finding stays when one of the origin fields above is missing, set only inside an `if`, or set anywhere in the scope from request data, and also when the scope assigns `href` from request data, changes any of these fields with a compound assignment such as `+=`, or writes to the URL through a computed key such as `url[key]`. Changing `pathname` or other fields does not matter.

Request data comes from Express, Fastify, Koa, Hono, NestJS, Next.js, Remix, tRPC, GraphQL resolver, Socket.IO, Elysia, hapi, Oak, SvelteKit, Nuxt/h3 and AdonisJS handlers. SvelteKit handlers count without a `RequestEvent` annotation only in server modules: the exported verb handlers (`GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`) and `fallback` in `+server` files, `load` in `+page.server` and `+layout.server` files, and each entry of `export const actions` in `+page.server` files. A value export such as `export { handle as GET }` counts like the `export` keyword. An `actions` entry may name a function declared elsewhere in the module, including through TypeScript expression wrappers. The rule traces `url.href`. It leaves out `url.origin` and `url.host` because their source depends on the deployment's origin and proxy settings. A `load` in a universal `+page.ts` or `+layout.ts` also counts for this rule (and `open-redirect`), because it runs on the server during the first page render: its `params` and `url` are request data. Other rules leave it out, since it is also bundled for the browser and cannot reach their server-only sinks. A URL passed to the `fetch` the load receives in its event is not checked yet; the global `fetch` is. Nuxt's auto-imported h3 helpers, such as `getQuery`, `readBody`, `getRouterParam` and `readMultipartFormData`, count inside `defineEventHandler`, `eventHandler` or `defineCachedEventHandler`, or inside a function of the same file passed to one by name, including through TypeScript expression wrappers, in files under `server/api/`, `server/routes/` or `server/middleware/`. Imports from `#imports` count the same way, and imports from `h3` or `nitropack` count anywhere, also through a namespace import such as `h3.getQuery(event)`; `getRequestURL(event)` is request data for its path, query and `href`, not its `origin` or `host`; a helper of that name the project declares itself, or imports from any other module, does not count. AdonisJS counts through a parameter typed `HttpContext` from `@adonisjs/core/http` (`HttpContextContract` from `@ioc:Adonis/Core/HttpContext` in v5), or through a destructured `{ request }` or `{ params }` first parameter of a class method under `app/controllers/` when that parameter has no type annotation or is typed `any`. `request.only([...])` is an explicit field pick, so its result is request text but not the whole body. `readValidatedBody`, `getValidatedQuery` and Adonis `request.validateUsing` are not supported as sources yet: their results still hold request data, but they are not traced.

The rule also traces a whole URL object returned by h3's `getRequestURL(event)` when it is used as a destination, directly or through a local alias. Individual properties use the existing field rules. Host and origin depend on how the server and any trusted proxy derive the incoming request URL. An unconditional assignment of a complete HTTP(S) literal to a local alias's `href` fixes the destination before use. A host-only assignment can preserve the original port. [h3 request utilities](https://v1.h3.dev/utils/request) · [H3 migration guide](https://h3.dev/migration)

By default only one proven form shows: a function reads the request's query, body or route parameters and sends a request to the host that value names, and nothing in that function or registered next to it could refuse the host. A helper that receives the value, a condition on it, route middleware or a schema, a custom agent, and options Loadwise cannot read all keep the finding hidden. Testing only that the value is present does not. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is hidden by default except when Loadwise confirms the following behavior. This function reads the request's query, body or route parameters and sends a request to the host that value names, with no check on it in this function first. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "ssrf-request-url": "off" }
}
```

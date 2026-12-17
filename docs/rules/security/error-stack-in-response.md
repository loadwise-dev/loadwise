---
id: error-stack-in-response
title: error-stack-in-response
description: "An HTTP response includes an internal error stack."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

An error `.stack` is written into a response body. A whole error object is contextual. Code that runs only outside production is clean.

Response writers it recognizes:

- **Express, Fastify, Koa and Nest**: `res.send`/`json`/`end`, `reply.send`, `ctx.body = ...`, and Nest `HttpException` bodies.
- **Web and Next**: `new Response(...)`, `Response.json(...)`, `NextResponse.json(...)`, and the value a `'use server'` action returns.
- **Hono**: `c.json`, `c.text`, `c.html` and `c.body` in a route handler or an `app.onError` handler of a `new Hono()` app. Error handlers can be inline or directly registered by a local function or const name.
- **SvelteKit** (`@sveltejs/kit`): `json(body)` and `error(status, body)`, also through a namespace import (`kit.json(...)`).
- **Remix and React Router**: `json` and `data` from `@remix-run/node`, `@remix-run/cloudflare`, `@remix-run/deno`, `@remix-run/server-runtime` or `react-router`.
- **h3, Nitro and Nuxt**: an object a `defineEventHandler` handler returns, and `createError(...)` (also `h3.createError(...)` through a namespace import). Only the stack and a whole error in `data` count there: h3 keeps `cause` on the server, drops the stack outside debug mode, and masks a returned `Error`. Options and `data` written as shorthand, spread from a `const` object or held behind local `const` aliases are read. A later named option replaces an earlier option of the same name in readable spreads. An unreadable later spread or computed key can replace an earlier data option. Direct getter returns count as data when the return expression is visible. Nuxt's auto-imported helpers count in `server/` files, also when the generated `.nuxt` declarations are loaded.
- **GraphQL servers**: Apollo (and Nest `GraphQLModule`) `includeStacktraceInErrorResponses: true`, and a stack read that reaches the result of an Apollo `formatError`, Mercurius `errorFormatter` or express-graphql `customFormatErrorFn`, written inline, as a method of the options, or passed by name from a function declared in the same file. Apollo sends stacks outside production by default, so only the literal `true` is reported.

An object a `'use server'` action or an h3 handler returns through local `const` aliases (`const body = { ... }; return body;`) counts as the returned object. For a direct return or a direct `createError` call with literal options, the checker ignores fields definitely replaced by primitive literals through the same local binding immediately before the response. Other fields still count.

Left out: values returned through a call that builds the payload, a formatter stack stored in a local variable or passed to a helper, and Hono handler bindings imported from another file or passed through an alias; Apollo Server 3's `debug: true` (Apollo Server 3 is end-of-life), and Hono error handlers whose `err` has no type, since the error is recognized from its type.

A response that uses an imported `IS_PRODUCTION` flag to replace a stack with `undefined` appears with `--all-findings`. Verify that the deployment sets the flag correctly and that the production response omits the stack.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "error-stack-in-response": "off" }
}
```

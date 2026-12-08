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
- **Hono**: `c.json`, `c.text`, `c.html` and `c.body` in a route handler or an `app.onError` handler of a `new Hono()` app.
- **SvelteKit** (`@sveltejs/kit`): `json(body)` and `error(status, body)`.
- **Remix and React Router**: `json` and `data` from `@remix-run/node`, `@remix-run/cloudflare`, `@remix-run/deno`, `@remix-run/server-runtime` or `react-router`.
- **h3, Nitro and Nuxt**: an object a `defineEventHandler` handler returns, and `createError(...)`. Only the stack and a whole error in `data` count there: h3 keeps `cause` on the server, drops the stack outside debug mode, and masks a returned `Error`. Nuxt's auto-imported helpers count in `server/` files.
- **GraphQL servers**: Apollo (and Nest `GraphQLModule`) `includeStacktraceInErrorResponses: true`, and a stack read that reaches the result of an Apollo `formatError`, Mercurius `errorFormatter` or express-graphql `customFormatErrorFn`. Apollo sends stacks outside production by default, so only the literal `true` is reported.

Left out: Apollo Server 3's `debug: true` (Apollo Server 3 is end-of-life), and Hono error handlers whose `err` has no type, since the error is recognized from its type.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "error-stack-in-response": "off" }
}
```

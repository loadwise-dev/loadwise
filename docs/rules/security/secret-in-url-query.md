---
id: secret-in-url-query
title: secret-in-url-query
description: "A password, token or API key is passed in a URL query string."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

A password, token or API key is read from, or sent in, a URL query string, where it ends up in access logs, browser history and Referer headers.

In Nuxt and h3 handlers, the rule reads credential fields from `getQuery(event)` on the handler's own event. In AdonisJS controller actions and route callbacks, it reads them from `request.qs()` on the handler's context. The field must be named directly (`.apiKey` or `['api_key']`). Body readers such as `readBody(event)` and `request.body()`, and mixed inputs such as `request.input()`, are not reported.

In Express, Next.js, Fastify, hapi and Koa code, the rule reads credential fields from the request's `query` object (`req.query`, or `ctx.query` and `ctx.request.query` in Koa). The request must be the function's first parameter, recognized either by the name of its imported type or by how the function is registered. The recognized types are `NextApiRequest` from `next`, `Request` from `express` or `@hapi/hapi`, `FastifyRequest` from `fastify`, `Context` or `ParameterizedContext` from `koa`, `RouterContext` from `@koa/router` or `koa-router`, and a `const` function typed `RequestHandler` from `express`. The recognized registrations are a callback passed to `use`, `all` or an HTTP method on an `express()` app or `Router()`, a `handler` in a hapi `server.route()` call, and an inline or named Koa middleware or router callback. Aliases such as `const query = req.query` are followed, as is a `let` that is never reassigned. A first parameter declared with any other type, an unrelated object with a `query` property, and a plain `=` assignment to, or `delete` of, a query field are not reported.

## How to review or fix

Send it in a header or the body. Reset, verify and invite tokens, and map or weather APIs that require a query key, are contextual.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "secret-in-url-query": "off" }
}
```

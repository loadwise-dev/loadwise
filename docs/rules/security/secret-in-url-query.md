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

In Express, Next.js, Fastify and hapi handlers, the rule checks credential reads from `req.query`. In Koa, it checks `ctx.query` and `ctx.request.query`. The parameter name can vary. The rule identifies the first parameter as the request or context in two ways.

- **Imported types.** Supported parameter types include `NextApiRequest` from `next`, `Request` from `express` or `@hapi/hapi`, `FastifyRequest` from `fastify`, `Context` or `ParameterizedContext` from `koa`, and `RouterContext` from `@koa/router` or `koa-router`. An Express handler variable typed as `RequestHandler` from `express` also qualifies, whether declared with `const`, `let` or `var`.
- **Handler registration or export.** Examples include inline callbacks passed to `use`, `all`, `get` or `post` on an Express app or router, a `handler` in a single route object passed to `server.route()` in hapi, Fastify route handlers, default exports in Next.js Pages API routes, and inline or named Koa middleware and router callbacks. Registration or export can establish the source for an untyped first parameter. For Fastify and Next.js Pages API handlers, use the supported request types above. A custom annotation on the first parameter can prevent the rule from recognizing query reads.

The rule follows aliases such as `const query = req.query` and `let` bindings that are never reassigned. An unrelated object's `query` property, a plain assignment (`=`) to a query field and a `delete` of that field do not count as request query reads.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Send it in a header or the body. Reset, verify and invite tokens, and map or weather APIs that require a query key, are contextual.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "secret-in-url-query": "off" }
}
```

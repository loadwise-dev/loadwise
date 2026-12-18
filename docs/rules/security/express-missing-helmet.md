---
id: express-missing-helmet
title: express-missing-helmet
description: "A Node server (Express, NestJS, Fastify, Koa or Hono) starts without security headers middleware (contextual: a proxy may set them)."
checker: security
group: "Rules"
impact: low
fixable: inline
---

## What it flags

A Node server (Express, NestJS, Fastify, Koa or Hono) starts without security headers middleware (contextual: a proxy may set them).

The finding is on the server start, and any non-test source in the server's own package that imports the framework's header middleware or sets `X-Content-Type-Options` or `Strict-Transport-Security` by hand silences it:

| Server start                                                    | Middleware that counts                               |
| --------------------------------------------------------------- | ---------------------------------------------------- |
| Express `app.listen()`                                          | `helmet`, `lusca`                                    |
| NestJS `app.listen()` after `NestFactory.create()`              | `helmet`; `@fastify/helmet` with the Fastify adapter |
| Fastify `app.listen()` on `Fastify()` or `require('fastify')()` | `@fastify/helmet`, `fastify-helmet`                  |
| Koa `app.listen()` on `new Koa()`                               | `koa-helmet`                                         |
| Hono `serve()` from `@hono/node-server`                         | `secureHeaders()` from `hono/secure-headers`         |

Not checked: Hono on Cloudflare Workers, Bun or Deno (the runtime serves the exported app, so there is no start call), a Koa or Fastify app started through `http.createServer()`, and Fastify apps started by `fastify-cli`. AdonisJS is not checked: its Shield middleware sets these headers by default. Test files are skipped.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "express-missing-helmet": "off" }
}
```

---
id: express-missing-compression
title: express-missing-compression
description: "A Node server (Express, NestJS, Fastify, Koa or Hono) registers no response compression middleware."
checker: performance
group: "Source checks"
impact: low
fixable: inline
---

## What it flags

A server starts and no project file imports a compression middleware. Findings are lower confidence, because a reverse proxy may already compress responses.

| Server start                                                    | Middleware that counts                                      |
| --------------------------------------------------------------- | ----------------------------------------------------------- |
| Express `app.listen()`                                          | `compression`, `shrink-ray-current`                         |
| NestJS `app.listen()` after `NestFactory.create()`              | `compression`; `@fastify/compress` with the Fastify adapter |
| Fastify `app.listen()` on `Fastify()` or `require('fastify')()` | `@fastify/compress`                                         |
| Koa `app.listen()` on `new Koa()`                               | `koa-compress`                                              |
| Hono `serve()` from `@hono/node-server`                         | `compress()` from `hono/compress`                           |

Hono on Cloudflare Workers, Bun or Deno is not checked: the runtime serves the exported app and the platform usually compresses responses.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Add the middleware from the table, or leave it if your proxy or CDN already compresses. Test files are not checked.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "express-missing-compression": "off" }
}
```

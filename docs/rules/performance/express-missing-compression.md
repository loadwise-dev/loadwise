---
id: express-missing-compression
title: express-missing-compression
description: "A Node server (Express, NestJS, Fastify, Koa or Hono) registers no response compression middleware."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

A server starts and no project file imports a compression middleware. Reported as contextual: a reverse proxy may already compress responses.

| Server start                                                    | Middleware that counts                                      |
| --------------------------------------------------------------- | ----------------------------------------------------------- |
| Express `app.listen()`                                          | `compression`, `shrink-ray-current`                         |
| NestJS `app.listen()` after `NestFactory.create()`              | `compression`; `@fastify/compress` with the Fastify adapter |
| Fastify `app.listen()` on `Fastify()` or `require('fastify')()` | `@fastify/compress`                                         |
| Koa `app.listen()` on `new Koa()`                               | `koa-compress`                                              |
| Hono `serve()` from `@hono/node-server`                         | `compress()` from `hono/compress`                           |

Hono on Cloudflare Workers, Bun or Deno is not checked: the runtime serves the exported app and the platform usually compresses responses.

## How to review or fix

Test files are skipped.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "express-missing-compression": "off" }
}
```

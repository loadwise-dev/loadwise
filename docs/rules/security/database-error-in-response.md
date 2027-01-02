---
id: database-error-in-response
title: database-error-in-response
description: "An HTTP response includes a raw database error message."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

A 5xx response sends a raw database error, or its message, caught from a database call. Driver messages reveal table, column and constraint names; log the error and return a generic message. Express error middleware is contextual.

A response with no status counts as well (it is sent as 200). It covers the same response writers as [`error-stack-in-response`](error-stack-in-response.md): Express, Fastify, Nest, `Response`/`NextResponse`, Hono `c.json`/`c.text`, SvelteKit `json` and `error`, Remix and React Router `json` and `data`, objects an h3 `defineEventHandler` returns, the `data` of h3 `createError(...)` (which answers 500 unless `statusCode` says otherwise), and values a `'use server'` action returns, including payloads held in a local `const`. A later property replaces an earlier property of the same name in readable `createError` spreads. The database check uses the final status and data, follows local `const` alias chains, and uses the precedence of the resolved h3 error class when both status aliases occur. Alias precedence remains uncertain without that type information. For a direct return or a direct `createError` call with literal options, the checker ignores fields definitely replaced by primitive literals through the same local binding immediately before the response. The `err.message` of an inline or directly registered local Hono `app.onError` handler is contextual, like Express error middleware, when the project depends on a database driver. A status passed as a literal 4xx is treated as a mapped error and skipped, and so is a computed status for the other response writers; the `data` of an h3 `createError(...)` keeps the database check when its status is computed, because it can be a 5xx at runtime.

GraphQL Yoga with `maskedErrors: false` is contextual when the project depends on a database driver: Yoga then sends every resolver error message to the client.

Left out: h3 `createError({ statusMessage: err.message })`, because setting the status message from the error is h3's documented pattern and reporting it would flag most Nuxt error handlers (a known gap); Apollo and Mercurius, which do not mask resolver errors by default, so there is no setting to flag.

This rule is hidden by default except when Loadwise confirms the following behavior. The error sent to the client comes from a `try` block that awaits a database call, or is tested or typed as a database driver error. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "database-error-in-response": "off" }
}
```

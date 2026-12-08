---
id: graphql-batching-unbounded
title: graphql-batching-unbounded
description: "GraphQL query batching is enabled without a batch size, query depth, or cost/complexity limit."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

GraphQL query batching is enabled without a batch size, query depth, or cost/complexity limit.

- **Apollo Server** (`allowBatchedHttpRequests: true`), **GraphQL Yoga** (`batching: true`), `express-graphql` and NestJS `GraphQLModule.forRoot`: quiet when `batching.limit`, `maxBatchSize`, `batchLimit`, or a depth, complexity or cost rule in `validationRules` or `plugins` is set.
- **Mercurius**: `app.register(mercurius, { allowBatchedQueries: true })`, with `mercurius` imported or required. Quiet when `queryDepth` or `onlyPersisted: true` is set, `validationRules` names a depth, complexity or cost rule or uses one imported from such a package under any name (for example `depthLimit(5)` from `graphql-depth-limit`), or `validationRules` is a variable or function that cannot be read. Mercurius has no batch size option.

```ts
app.register(mercurius, { schema, resolvers, allowBatchedQueries: true });
```

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "graphql-batching-unbounded": "off" }
}
```

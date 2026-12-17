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
- **Mercurius**: `app.register(mercurius, { allowBatchedQueries: true })`, including imported or required plugins held in a `const`. The rule reads the effective options in object literals and local `const` objects that are used only by this call. It resolves known batching flags and single-use const spreads when their properties are readable. An unset, `null`, or `undefined` `queryDepth` provides no limit, including when held in a local constant. The check stays quiet when options may enforce a depth limit, restrict queries with `onlyPersisted: true`, or pass a depth, complexity, or cost validation rule. A validation rule counts only when it applies a limit: a depth, complexity or cost term in a comment, an error message, an empty visitor or an uncalled reference is not a limit. A callback in a returned validation visitor that the rule cannot read stays unclassified, since GraphQL invokes it, including Enter/Leave handlers, nested node-kind objects, methods and accessor values; computed visitor keys are resolved through local constants when readable, a getter that executes a call the rule cannot read also stays unclassified, and a helper the validation function never calls is not a limit. Statically false persisted-only options, including local const aliases and simple boolean expressions and literal comparisons, do not count as a limit. It reads empty local `validationRules` arrays, readable array spreads, and arrays containing stable local functions. It can also recognize a rule created by an imported limit package and stored in a local `const`. Unreadable options or validation rules stay quiet. Mercurius has no batch size option.

```ts
app.register(mercurius, { schema, resolvers, allowBatchedQueries: true });
```

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "graphql-batching-unbounded": "off" }
}
```

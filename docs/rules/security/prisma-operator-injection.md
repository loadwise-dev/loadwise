---
id: prisma-operator-injection
title: prisma-operator-injection
description: "Request data can introduce filter operators into a Prisma `where`."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

Request data that can arrive as an object (`req.body`, `req.query`, a parsed JSON body) is a field value in the `where` of a Prisma `findFirst`, `findFirstOrThrow`, `findMany`, `count`, `aggregate`, `groupBy`, `updateMany`, `updateManyAndReturn` or `deleteMany`, or is the whole `where` or spread into it. Prisma reads an object there as a filter, so `where: { resetToken: req.body.token }` given `{ "not": "" }` or `{ "startsWith": "" }` matches a row whose token the caller does not know. The rule requires a `where` filter resolved from the query options.

Values inside `AND`, `OR` and `NOT` are checked the same way, including spreads of inline arrays and single-use local `const` array literals. A request array spread into them supplies whole `where` objects. Relation filters (`some`, `every`, `none`, `is`, `isNot`) and to-one relation fields (`where: { author: { email } }`) are checked as nested `where` objects. A local `const where` object's fields reflect definite writes before the query. Conditional writes keep earlier field values possible. The rule recognizes statically known computed keys and stops following a filter when its current branch revisits the same object or array.

The call must be on a model delegate whose types come from `@prisma/client`, or on a client created here with `new PrismaClient()`, also through a saved delegate (`const users = prisma.user`). A client generated to a custom output path inside the project has no package evidence, so it stays quiet.

It stays quiet when:

- the value is coerced (`String(x)`, `Number(x)`, a template string), checked with `typeof x === 'string'`, typed `string` or validated with a schema first;
- the code wrote the filter object itself, such as `{ equals: value }` or `{ contains: term }`, where Prisma checks each operand's type;
- the call is `findUnique`, `findUniqueOrThrow`, `update`, `delete` or `upsert`, whose unique `where` rejects most operator objects. Since Prisma 5 such a `where` may also hold non-unique fields, which do take operator objects; telling them apart needs the schema, so they are not checked.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Pass `String(value)`, wrap it as `{ equals: value }`, or validate the body with a schema that requires strings.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-operator-injection": "off" }
}
```

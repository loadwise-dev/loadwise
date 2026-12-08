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

Request data that can arrive as an object (`req.body`, `req.query`, a parsed JSON body) is a field value in the `where` of a Prisma `findFirst`, `findFirstOrThrow`, `findMany`, `count`, `updateMany`, `updateManyAndReturn` or `deleteMany`, or is the whole `where` or spread into it. Prisma reads an object there as a filter, so `where: { resetToken: req.body.token }` given `{ "not": "" }` or `{ "startsWith": "" }` matches a row whose token the caller does not know. Values inside `AND`, `OR` and `NOT` are checked the same way.

The call must be on a model delegate whose types come from `@prisma/client`, or on a client created here with `new PrismaClient()`. A client generated to a custom output path inside the project has no package evidence, so it stays quiet.

It stays quiet when:

- the value is coerced (`String(x)`, `Number(x)`, a template string), checked with `typeof x === 'string'`, typed `string` or validated with a schema first;
- the code wrote the filter object itself, such as `{ equals: value }` or `{ contains: term }`, where Prisma checks each operand's type;
- the call is `findUnique`, `findUniqueOrThrow`, `update`, `delete` or `upsert`, whose unique `where` rejects most operator objects.

## How to review or fix

Pass `String(value)`, wrap it as `{ equals: value }`, or validate the body with a schema that requires strings.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "prisma-operator-injection": "off" }
}
```

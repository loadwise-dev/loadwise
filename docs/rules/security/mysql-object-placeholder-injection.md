---
id: mysql-object-placeholder-injection
title: mysql-object-placeholder-injection
description: "Request data that can be an object is bound to a MySQL `?` placeholder."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A `mysql` or `mysql2` `query()` binds request data that can arrive as an object (`req.body`, `req.query`, a parsed JSON body) to a `?` placeholder. Their escaping expands an object into `` `key` = 'value' `` pairs, so `SELECT * FROM users WHERE email = ? AND password = ?` given `{ "password": 1 }` as the password compares the column with itself and matches every row.

The connection or pool must come from `mysql` or `mysql2`, by its type or by the `createConnection`/`createPool` call that created it. The SQL text must be a literal (or a `const` holding one), so each value can be matched to its placeholder. Values are read from `query(sql, [values])`, `query(sql, value)` and `query({ sql, values })`.

It stays quiet when:

- the value is coerced (`String(x)`, `Number(x)`, a template string), checked with `typeof x === 'string'`, typed `string` or validated with a schema first;
- the placeholder follows `SET`, which takes an object of columns on purpose (whether its keys are allowed is `mass-assignment`);
- the placeholder is `??`, which binds an identifier;
- the call is `execute()`, a prepared statement that binds an object as one value;
- the connection was created with `stringifyObjects: true`.

## How to review or fix

Pass `String(value)`, or validate the body with a schema that requires strings.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mysql-object-placeholder-injection": "off" }
}
```

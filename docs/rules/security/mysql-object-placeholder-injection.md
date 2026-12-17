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

The connection or pool must come from `mysql` or `mysql2`, by its type or by the `createConnection`/`createPool` call that created it. The SQL text must be a literal (or a `const` holding one), so each value can be matched to its placeholder. Values are read from `query(sql, [values])`, `query(sql, value)` and `query({ sql, values })`, with the options or the values array also held in a local `const`. The scanner honors duplicate property order, literal object spreads, stable local literal spreads and statically known computed option keys. An opaque later spread or a detected mutation of the option or values list before the call makes the affected static binding unknown. Inline array spreads contribute their exact elements in order. A spread of unknown length makes every following binding position uncertain. A values array that is itself request data (`query(sql, req.body.values)`) is reported when the SQL has more than one placeholder, and an object literal bound to `?` is reported when request keys are spread into it (`[{ ...req.body }]`).

The driver fills `?` inside quoted strings and comments too, so those placeholders count like any other.

It stays quiet when:

- the value is coerced (`String(x)`, `Number(x)`, a template string), checked with `typeof x === 'string'`, typed `string` or validated with a schema first;
- the placeholder follows `SET`, also past a `/* */`, `--` or `#` comment, which takes an object of columns on purpose (whether its keys are allowed is `mass-assignment`);
- the placeholder is `??`, which binds an identifier;
- the call is `execute()`, a prepared statement that binds an object as one value;
- the connection was created with `stringifyObjects: true`, and the effective option stays enabled. Later computed keys and calls such as `Object.assign` can change it.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Pass `String(value)`, or validate the body with a schema that requires strings.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "mysql-object-placeholder-injection": "off" }
}
```

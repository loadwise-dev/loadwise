---
id: unchecked-json-cast
title: unchecked-json-cast
description: "Parsed JSON, a response body or a request body is cast to a type without a schema check or type guard."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

A TypeScript cast of untyped outside data to a specific type: `JSON.parse(text) as T`, `(await response.json()) as T`, `response.json() as Promise<T>` and `req.body as T`. The cast tells the compiler the shape is right without checking it, so a missing or wrongly typed field passes type checking and fails later, far from the boundary.

The data comes straight from a request when it is `req.body` or `ctx.request.body`, `await request.json()` on a handler's request parameter, or `JSON.parse(event.body)` in a Lambda handler. These casts are not marked contextual, but like every finding of this rule they are hidden by default. Casts to a type parameter of the enclosing function are contextual. A cast of the request body is marked `confidence: "confirmed"` when one of its fields reaches a string method with no type check, because any caller chooses the body.

Casts of parsed text and fetch responses are usually contextual. They are not when a field with a string fallback reaches an unguarded string method. For example, `const message = data.message ?? ''` still lets a number reach `message.trim()`. Using `|| ''` also lets nonzero numbers through. Check the field's type before calling the method.

The rule follows one local `const` alias. It stays quiet when the same function validates the input or the cast result with a schema or guard. Examples include zod, valibot, yup, joi, superstruct or io-ts (`parse`, `safeParse`, `validate`, `decode`, `is`, `assert`), typia, ajv, TypeBox `Check`, class-validator and class-transformer (`validate`, `validateOrReject`, `plainToInstance`), or a named guard such as `isOrder(value)` or `parseOrder(value)`. The global number checks `isNaN` and `isFinite`, and methods of JavaScript globals or Node built-in modules such as `Date.parse`, `Object.is` and `path.parse`, do not count as validation. Casts that claim nothing beyond the parser's own result (`unknown`, primitives, `object`, `Record<string, unknown>`, `unknown[]`, fields typed `unknown`, `Partial<T>`, optionally with `| null`) and `JSON.parse(JSON.stringify(value))` clones are also left alone. Test, generated and vendored files are skipped.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review

Validate the value with a schema at the boundary, such as `OrderInput.parse(req.body)` with zod, or narrow it with a type guard. Answer a request with a 400 when validation fails. Mark a trusted source with `// loadwise-reviewed unchecked-json-cast -- <reason>` on the line above.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unchecked-json-cast": "off" }
}
```

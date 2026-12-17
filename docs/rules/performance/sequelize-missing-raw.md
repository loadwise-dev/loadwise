---
id: sequelize-missing-raw
title: sequelize-missing-raw
description: "A Sequelize read query is returned or serialized without raw: true, paying full model instance construction overhead."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A Sequelize `findAll`, `findOne`, `findByPk` or `findAndCountAll` read is returned or JSON-serialized without `raw: true` in its options.

It follows the result through a `const` alias, an object or array literal that is returned or serialized (`res.json({ users })`), a chained response such as `res.status(200).json(users)`, an indexed element (`res.json(users[0])`), a `.map` callback that only reads attributes visible in the queried model, including the default `id` of a simple definition, and `.then` or `.catch` callbacks whose chain value is returned or serialized. A result returned from an array callback, `.finally` or `forEach` goes back to code it does not follow, so it stays quiet. A captured result returned from a nested closure also stays quiet because it can expose model instances to the caller.

It skips reads whose options set `raw`, `plain` or `include`, results used through instance methods or handed to other code (including a shorthand `{ user }` passed to a function, a spread, or a projection that returns the whole model instance or reads `dataValues`, an instance method as a value, or another instance-only member), models that define getters, `VIRTUAL` attributes or a custom `toJSON`, receivers it cannot tie to a Sequelize model, and models whose full definition it cannot see, such as a model that extends an intermediate base class or whose `init` call is in another file or built from values it cannot read.

It recognizes a model as a class that extends `Model` imported from `sequelize`, `sequelize-typescript` or `@sequelize/core` (named, namespace, default or destructured `require`) and is set up by a readable `init` call in the same file or by a `@Table` decorator imported by name from `sequelize-typescript`, or as a variable initialized with `sequelize.define(...)` whose attributes and options it can read. Getters, `toJSON` and `VIRTUAL` definitions count for the queried model unless they belong to another model: a member of another class, or part of another model's `init` or `define` arguments. One inside a function body could patch any model, so it always counts. An attribute value is readable when it is a Sequelize data type, an object literal without spreads, a literal, a conditional between readable values, or a `const` holding one; a parameter, a member of a project object or a project helper call keeps the rule quiet, as does a getter added later with `attribute.get = fn` or `attribute['get'] = fn`.

The rule follows an indexed element on the left of a `??` expression through output aliases and known attribute reads. Reads inside closures that a factory returns directly, through a local constant, or in a conditional branch stay quiet. A local `const` used only in an inline configuration argument for another recognized model belongs to that model.

Other forms, such as class expressions, namespace-qualified decorators, `scope(...)` receivers and models reached through aliases, stay quiet.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Add `raw: true` to the options when callers only need the column values. Raw rows skip getters, virtual attributes, instance methods and the model's `toJSON`, so check that nothing reading the result relies on them before changing the query.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "sequelize-missing-raw": "off" }
}
```

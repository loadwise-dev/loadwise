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

It skips reads whose options set `raw`, `plain` or `include`, results used through instance methods, models that define getters, `VIRTUAL` attributes or a custom `toJSON`, receivers it cannot tie to a Sequelize model, and models whose full definition it cannot see, such as a model that extends an intermediate base class or whose `init` call is in another file or built from values it cannot read.

It recognizes a model as a class that extends `Model` imported from `sequelize`, `sequelize-typescript` or `@sequelize/core` (named, namespace, default or destructured `require`) and is set up by a readable `init` call in the same file or by a `@Table` decorator imported by name from `sequelize-typescript`, or as a variable initialized with `sequelize.define(...)` whose attributes and options it can read. Other forms, such as class expressions, namespace-qualified decorators, `scope(...)` receivers and models reached through aliases, stay quiet.

## How to review or fix

Add `raw: true` to the options when callers only need the column values. Raw rows skip getters, virtual attributes, instance methods and the model's `toJSON`, so check that nothing reading the result relies on them before changing the query.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "sequelize-missing-raw": "off" }
}
```

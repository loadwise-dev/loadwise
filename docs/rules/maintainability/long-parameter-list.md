---
id: long-parameter-list
title: long-parameter-list
description: "A function takes more positional parameters than the configured limit."
checker: maintainability
group: "What gets checked"
impact: low
fixable: inline
---

## What it flags

A function with a body takes more positional parameters than the configured limit (5 by default). A destructured object counts as one. Constructors with decorators or parameter properties (dependency injection lists) and parameters with decorators (`@Body()`, `@Param()`) are not counted.

A function whose parameters somebody else decides is only shown with `--all-findings`: a method that overrides one of its base class, a callback that the receiving class or a desktop framework calls, a function that is only registered or passed on as a value, and a Rust function that an attribute exposes to a framework. So is a function whose arguments are named in a list beside it that its caller reads in order. The same applies to a function written directly in a `replace` or `replaceAll` call after a regular expression, as in `text.replace(/(a)(b)/, (match, first, second) => ...)`, because `replace` decides what it receives. It also applies to a Go function that Wire reads as a template: it calls `wire.Build` in a file with the `wireinject` build tag.

## How to review or fix

Pass related values as one object.

When Loadwise can find every direct call of a local helper, the fix groups its parameters into one object and updates those calls. For a `private` class method it needs review.

To change the limit, set it in `loadwise.config.json`:

```json
{
  "maintainability": { "limits": { "longParameterCount": 7 } }
}
```

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "long-parameter-list": "off" }
}
```

This rule also checks Python functions, Go functions and methods, Java and C# methods, and free functions and inherent methods in Rust. Grouped Go parameter names each count once. A Rust destructuring pattern occupies one argument slot, and Rust `self`, Go receiver declarations, and Java receiver parameters are excluded. The polyglot check skips Python class methods with an ambiguous receiver, Java and C# constructors, declarations without bodies, explicit interface or trait implementations where visible, and generated signatures. Polyglot findings are report-only.

Framework-supplied parameters are not counted, as in TypeScript. The polyglot check skips test files (test folders, pytest `test_*.py`, `*_test.py` and `conftest.py`, Go `_test.go`, Java and C# `*Test`, `*Tests` and `*IT` classes, and `src/test/`) and decorated Python functions such as FastAPI routes, click commands and pytest fixtures. It does not count Java parameters with an annotation (`@RequestParam`), C# parameters with an attribute (`[FromQuery]`), Python parameters filled by `Depends(...)` or `Security(...)`, or Python parameters after a bare `*`, `*args` or `**kwargs`, which callers pass by name.

An object with a `level` and `options` sets the rule's threshold. It takes a `maxParams` option, a positive integer. The rule then reports a function with more than `maxParams` counted parameters. Without the option, the limit comes from the maintainability policy's `limits.longParameterCount`, or 5 when the policy does not set it.

```json
{
  "rules": {
    "long-parameter-list": { "level": "warn", "options": { "maxParams": 7 } }
  }
}
```

`level` is required: `"warn"` reports findings without changing the exit code. An `overrides` entry can set different options for the files it matches, and its options win over the top-level ones.

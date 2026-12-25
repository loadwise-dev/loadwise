---
id: rust-unsafe-raw-pointer-deref
title: rust-unsafe-raw-pointer-deref
description: "A raw pointer dereference in an unsafe block bypasses Rust memory safety guarantees."
checker: security
group: "Polyglot source checks"
impact: medium
fixable: manual
---

## What it flags

A raw pointer is dereferenced in an `unsafe` block. The rule recognizes explicit raw-pointer casts and simple local or parameter bindings with known raw-pointer types. Ordinary Rust references stay quiet.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise sec polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Verify pointer validity and alignment or use safe abstractions.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "rust-unsafe-raw-pointer-deref": "off" }
}
```

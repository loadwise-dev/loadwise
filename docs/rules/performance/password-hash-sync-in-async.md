---
id: password-hash-sync-in-async
title: password-hash-sync-in-async
description: "A synchronous bcrypt or argon2 call blocks the event loop inside an async function."
checker: performance
group: "Source checks"
impact: high
fixable: inline
---

## What it flags

`hashSync`, `compareSync`, `genSaltSync` or `verifySync` from `bcrypt`, `bcryptjs` or `@node-rs/bcrypt`, or `hashSync`, `hashRawSync` or `verifySync` from `@node-rs/argon2`, in an async function or request handler blocks the event loop for the whole hash. A sync helper called on a request path is reported too. The `argon2` package has no sync API.

A sync bcrypt call reached through more than one helper is also reported, up to four project calls deep; for `@node-rs/argon2` only the direct call and one helper are followed.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use the promise form. The inline fix covers `bcrypt` and `bcryptjs`; rewrite `@node-rs` calls by hand.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "password-hash-sync-in-async": "off" }
}
```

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

A sync bcrypt call reached through more than one helper is also reported, up to four project calls deep; for `@node-rs/argon2` only the direct call and one helper are followed. A hash in a function that prompts at the terminal is only shown with `--all-findings`, because no other request waits on it. The same applies to a hash inside a React component with state, which runs in the browser.

This rule is shown by default: labelled sites from projects Loadwise was not tuned on admitted it. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Use the promise form. The inline fix covers `bcrypt` and `bcryptjs`; rewrite `@node-rs` calls by hand.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "password-hash-sync-in-async": "off" }
}
```

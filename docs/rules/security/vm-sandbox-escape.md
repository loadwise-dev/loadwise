---
id: vm-sandbox-escape
title: vm-sandbox-escape
description: "Node `vm`, `vm2` or a safe-eval-style package runs dynamic code or an untrusted context, risking host RCE."
checker: security
group: "Rules"
impact: critical
fixable: manual
---

## What it flags

Code that relies on a JavaScript "sandbox" that can be escaped to run code on the host:

- Node `vm` (`runInNewContext`, `runInContext`, `runInThisContext`, `new vm.Script`) given dynamic code or an untrusted context object. Fixed string literals stay quiet.
- `vm2`: every `new NodeVM(...)` or `new VM(...)`. It has known critical sandbox escapes.
- `safe-eval` and `notevil` (the module function and `notevil.eval`) given anything but fixed text. Both have public escapes.
- `static-eval` given an AST built from request data. It is meant for build-time code, so other inputs stay quiet. The parser input is followed through `const` locals, `let` or `var` locals with one initializer and no other writes, and destructuring (`const { body } = parse(source)`).

These packages count when imported, required (also `require('notevil')['eval']`) or loaded with `await import(...)`, and when called directly, with `new`, or through `.call` and `.apply` with an array literal. Request data passed as the scope of fixed `safe-eval` or `notevil` code is reported too, as the `vm` branch does for a context object.

`isolated-vm` is not reported: it runs code in a separate V8 isolate and is the recommended fix. notevil's `Function`/`FunctionFactory` exports are not checked yet.

By default only two proven forms show: data traced to an untrusted source that Node `vm` runs as code, and `new NodeVM` or `new VM` from `vm2`. The other findings are hidden, because the rule's precision on them is not yet proven. They appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

This rule is shown by default for two confirmed patterns. Data the analysis traced to an untrusted source reaches Node `vm`, which is not a security boundary. This code creates a `vm2` sandbox, and `vm2` has known escapes into the host process. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "vm-sandbox-escape": "off" }
}
```

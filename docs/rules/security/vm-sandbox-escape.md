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
- `static-eval` given an AST built from request data. It is meant for build-time code, so other inputs stay quiet.

`isolated-vm` is not reported: it runs code in a separate V8 isolate and is the recommended fix. notevil's `Function`/`FunctionFactory` exports are not checked yet.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "vm-sandbox-escape": "off" }
}
```

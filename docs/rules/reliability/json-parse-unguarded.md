---
id: json-parse-unguarded
title: json-parse-unguarded
description: "JSON.parse reads outside input without a local catch. Malformed input throws unless a caller handles the error."
checker: reliability
group: "Source rules"
impact: medium
fixable: inline
---

## What it flags

Browser storage reads include `window.localStorage.getItem(key)` and `globalThis.sessionStorage["getItem"](key)`. A local variable or parameter named `localStorage` or `sessionStorage` does not establish a browser storage read. The rule also recognizes awaited `response["text"]()` calls through parentheses and type assertions.

`JSON.parse` of request, queue-message, file, fetch, storage or environment input outside a try/catch. A caller's catch can handle a private async helper's rejection when it awaits that helper. A bare `return readFileData()` inside the try can let the rejection escape.

Framework handlers that turn a throw into a 500, startup parses, and exported file readers in CLI tooling are contextual. For file input, Loadwise also recognizes an ES module that compares `process.argv[1]` with its own filename. Check how commands handle a file reader's error before changing its contract.

A parse of an environment variable is contextual: the deployment sets it, not a request. A parse of request data inside a handler that nothing there catches is marked `confidence: "confirmed"`, because any caller can send a malformed value.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "json-parse-unguarded": "off" }
}
```

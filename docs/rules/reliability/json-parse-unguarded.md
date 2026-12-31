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

A parse of an environment variable is contextual: the deployment sets it, not a request. A parse of request data inside a handler that nothing there catches is marked `confidence: "confirmed"`, because any caller can send a malformed value. That confirmation alone does not show the finding, so a request body parsed in a handler stays hidden by default.

The case shown by default is a socket one: a synchronous inline `message` listener of a Node websocket parses text from a client of a `ws` server, or from a remote `ws://` or `wss://` host written as a literal, with no `try`, in a project with no `uncaughtException` handler.

This rule is hidden by default except when Loadwise confirms the following behavior. This socket `message` listener parses text another party sends with no try, so a malformed message throws where nothing catches it and ends the Node process by default. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "json-parse-unguarded": "off" }
}
```

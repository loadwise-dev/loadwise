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

Startup parses and exported file readers in CLI tooling are contextual. For file input, Loadwise also recognizes an ES module that compares `process.argv[1]` with its own filename. Check how commands handle a file reader's error before changing its contract.

Environment values come from the deployment, so parsing one is contextual. An uncaught parse of request data can be marked `confidence: "confirmed"` because a caller can send malformed JSON. That rating alone does not make the finding visible by default. Framework handlers that turn a throw into a 500 usually appear only with `--all-findings`.

The development build makes an exception for an exported `async function POST(request: Request)` in a Next.js App Router route. For example, Loadwise shows `const data = JSON.parse(await request.text())` by default when the first use of the native request reads its body and there is no local catch. The handler can also store the text in a `const` and parse it in the next statement. A truthiness check only skips empty text. Malformed nonempty JSON rejects the handler, and the framework may still send an error response. Catch the parse error locally to return a 400 for invalid JSON.

Loadwise also shows a synchronous inline `message` listener on a Node WebSocket that parses text without a `try` in a project with no `uncaughtException` handler. The text must come from a client of a `ws` server or from a remote `ws://` or `wss://` host written as a literal.

This rule is shown by default for two confirmed patterns. This socket `message` listener parses text another party sends with no try, so a malformed message throws where nothing catches it and ends the Node process by default. Malformed JSON in the raw request body rejects this POST handler before it can respond. Other findings appear with `--all-findings`. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "json-parse-unguarded": "off" }
}
```

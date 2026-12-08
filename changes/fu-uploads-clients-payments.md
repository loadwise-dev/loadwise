---
section: Changed
---

- `upload-without-size-limit` reports express-fileupload `fileUpload()` without `limits.fileSize` and namespace calls `h3.readMultipartFormData(event)`. An h3 read now stays quiet only when an earlier statement rejects large requests before parsing (an `if` on `content-length` that throws or returns, or h3 2.x `assertBodySize`), not when the handler merely mentions the header.
- `upload-client-filename` covers express-fileupload `file.mv(…)` and `UploadedFile.name`, h3 2.x multipart parts, client names followed by a constant suffix or passed through `path.basename`, destructured typed parameters, `let` aliases that are never reassigned, busboy listeners and formidable rename callbacks passed by name, and fs functions imported under another name. A write `path-traversal` clears by a containment check keeps its overwrite finding.
- `ssrf-redirect-bypass` reports `ky['get'](url)`, superagent requests returned from `async` functions, held in a `const` and awaited later, or made on a `superagent.agent()`, and a `.redirects(n)` count other than a literal `0`.
- `retry-without-backoff` reports `.retry(n)` on superagent agent requests and retry loops around `ky['get'](url)`; `whole-payload-in-memory` reports `ky(url)['arrayBuffer']()`. Counts written with numeric separators (`1_000`) are read.
- `payment-missing-idempotency-key` reports a spread of a fixed-length tuple that ends before the options, `undefined` options, Stripe `transfers.createReversal` with options in the third argument, and legacy PayPal requests whose `PayPal-Request-Id` is set only after `execute()`, that write only other headers, or that go through a parenthesized or asserted argument or a bound `execute`.

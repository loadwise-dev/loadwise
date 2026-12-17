---
section: Changed
---

- `loop-copy-accumulator`, `unbounded-promise-all` and `array-repeated-find` trace where a collection comes from. A fixed set of at most 100 entries, such as a literal, an enum or a capped slice, makes the finding contextual. For a parameter, Loadwise follows the callers in other files of the program (up to 10, ignoring test-file callers unless the function itself is in a test file): any large caller keeps the finding, and only callers that all pass bounded collections make it contextual. A function reached as a value, a default export or one with more callers stays untraced.
- `loop-copy-accumulator` is contextual when each iteration awaits a `fetch`, because the request costs far more than the copy. `array-repeated-find` is contextual for a constant literal list of at most 32 entries and for values selected from that same list by a condition.

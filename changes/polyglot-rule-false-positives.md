---
section: Fixed
---

- `go-error-discarded` no longer reports `block, _ := pem.Decode(data)`, whose second result is the unparsed rest, the discarded shared flag in `value, err, _ := group.Do(...)` on a `singleflight.Group` parameter, or `_ = logger.Sync()` on a parameter typed as a zap logger. These exceptions check the imports for `encoding/pem`, `golang.org/x/sync/singleflight` and `go.uber.org/zap`, including named aliases.
- `java-sql-string-concat` and `csharp-ef-from-sql-raw` skip queries built from string literals and a single constant declared in the enclosing class (`static final String` in Java, `const string` in C#), possibly used more than once. The field must be initialized with a string literal or a concatenation of string literals. Queries that combine two different constants or append dynamic input are still reported.
- `rust-clone-in-loop` skips handle clones captured by a later `move` closure or `async move` block in the same loop body. The parameter must use a recognized path or explicit import for `Arc`, `Rc`, a standard library channel sender or a Tokio sender. Direct aliases such as `use std::sync::Arc as Shared;` qualify. Unrelated types and clones shadowed by pattern bindings still get a warning.

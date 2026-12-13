---
section: Fixed
---

- `go-error-discarded` no longer reports `block, _ := pem.Decode(data)`, whose second result is the unparsed rest, the discarded shared flag in `value, err, _ := group.Do(...)` on a `singleflight.Group` parameter, or `_ = logger.Sync()` on a parameter typed as a zap logger.
- `java-sql-string-concat` and `csharp-ef-from-sql-raw` no longer report a query built only from string literals and a single constant declared in the enclosing class (`static final String` in Java, `const string` in C#), possibly used more than once. A query that combines two different constants is still reported.
- `rust-clone-in-loop` skips handle clones captured by a later `move` closure or `async move` block in the same loop body. The parameter must use a recognized path or explicit import for `Arc`, `Rc`, a standard library channel sender or a Tokio sender. Unrelated types with the same name still get a warning.

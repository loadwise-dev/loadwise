---
section: Fixed
---

- `go-error-discarded` no longer reports `block, _ := pem.Decode(data)`, whose second result is the unparsed rest, the discarded shared flag in `value, err, _ := group.Do(...)` on a `singleflight.Group` parameter, or `_ = logger.Sync()` on a parameter typed as a zap logger.
- `java-sql-string-concat` and `csharp-ef-from-sql-raw` no longer report a query built only from string literals and a single constant declared in the enclosing class (`static final String` in Java, `const string` in C#), possibly used more than once. A query that combines two different constants is still reported.
- `rust-clone-in-loop` no longer reports `let sender = sender.clone();` when the source parameter is an `Arc`, `Rc`, `Sender` or `SyncSender` and a later `move` closure in the same loop body uses the clone. Its message now says the clone can allocate, since cloning an `Arc`, `Rc` or channel sender only bumps a count.

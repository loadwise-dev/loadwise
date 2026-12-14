---
id: rust-mutex-guard-across-await
title: rust-mutex-guard-across-await
description: "A standard Rust MutexGuard remains live across an await."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

The rule recognizes an explicitly typed `std::sync::MutexGuard` or a guard obtained by locking a `std::sync::Mutex` parameter. It checks later statements and the final expression in the same block for an await. A direct borrow such as `work(&guard)` keeps the guard live. The check stops at other uses that could transfer ownership. Review whether the lock can be released before suspension. An explicit drop, a completed inner scope, and Tokio async lock guards do not trigger the check.

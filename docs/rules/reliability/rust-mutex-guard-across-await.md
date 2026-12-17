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

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

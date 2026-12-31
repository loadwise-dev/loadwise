---
id: kotlin-run-blocking-in-suspend
title: kotlin-run-blocking-in-suspend
description: "A direct coroutine runBlocking call blocks the thread of a suspend function."
checker: reliability
group: "Source rules"
impact: low
fixable: manual
---

## What it flags

The optional Kotlin reliability checker recognizes direct `kotlinx.coroutines.runBlocking` calls in a suspend function. It checks explicit imports, aliases and `kotlinx.coroutines.*` in top-level functions and members of classes, interfaces or objects without declared supertypes. A member can also implement a simple interface declared in the same file if the interface has no supertypes and does not mention the imported name. Other derived types and extension functions can shadow the import through an implicit receiver, so the rule skips their unqualified calls. Review whether the blocking bridge can be replaced while preserving its cancellation, coroutine scope and completion behavior. Loadwise also scans Kotlin scripts with the `.kts` extension.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise rel polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

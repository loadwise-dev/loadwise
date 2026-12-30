---
id: csharp-sync-task-wait-in-async
title: csharp-sync-task-wait-in-async
description: "A C# async method waits synchronously on a recognized Task parameter."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

A synchronous wait on a Task can block the async method's thread. The check recognizes `Result`, `Wait(...)` and `GetAwaiter().GetResult()` on Task parameters with a qualified type or a visible `System.Threading.Tasks` import. It also recognizes static Task.WaitAll and Task.WaitAny calls with the same type qualification or import. It skips zero-timeout polls, waits in nested synchronous functions, known test paths, and positive completion guards recognized from IsCompleted or IsCompletedSuccessfully. An earlier await of the same parameter or an `await Task.WhenAll(...)` that lists it also establishes completion within the block, unless the parameter is reassigned or passed by `ref` or `out`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise rel polyglot <paths...>` does, and it needs the optional ast-grep program. Add `--all-findings` to see its findings, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

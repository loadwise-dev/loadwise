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

A synchronous wait on a Task can block the async method's thread. The check recognizes `Result`, `Wait(...)` and `GetAwaiter().GetResult()` on Task parameters with a qualified type or a visible `System.Threading.Tasks` import. It skips zero-timeout polls, waits in nested synchronous functions, known test paths, and positive completion guards recognized from IsCompleted or IsCompletedSuccessfully. An earlier await of the same parameter or an `await Task.WhenAll(...)` that lists it also establishes completion within the block, unless the parameter is reassigned or passed by `ref` or `out`.

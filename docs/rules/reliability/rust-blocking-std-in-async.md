---
id: rust-blocking-std-in-async
title: rust-blocking-std-in-async
description: "An async Rust function directly executes a synchronous standard-library call."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

A direct std::thread::sleep or std::fs::read in an async function can block an executor thread. The check skips synchronous functions and nested closures, including closures handed to a blocking worker. An async block inside an async function is checked when it is directly awaited or passed to a recognized Tokio spawn call. The same applies when the first use of a local binding in the same block awaits or spawns it. Deferred blocks need visible evidence that they run. Use the async equivalent or move synchronous work to a blocking worker supplied by the application.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

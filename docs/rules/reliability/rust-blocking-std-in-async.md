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

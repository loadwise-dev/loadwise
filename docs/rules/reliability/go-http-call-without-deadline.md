---
id: go-http-call-without-deadline
title: go-http-call-without-deadline
description: "A Go HTTP handler calls net/http without a local request timeout or deadline."
checker: reliability
group: "Source rules"
impact: low
fixable: manual
---

## What it flags

A direct net/http Get, Post or PostForm call in a function with a standard HTTP request parameter does not inherit cancellation from that inbound request. The report is advisory because the caller or transport can impose its own time limits. Review the timeout and cancellation policy before changing it.

This rule is hidden by default. `loadwise check` and `loadwise agent triage` do not run it. Only `loadwise rel polyglot <paths...>` does, and it needs the optional ast-grep program. It runs only with `--all-findings`, even when `rules` sets it to `"warn"` or `"error"`.

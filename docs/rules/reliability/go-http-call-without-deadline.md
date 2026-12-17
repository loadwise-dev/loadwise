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

This rule runs only with `loadwise rel polyglot <paths...> --all-findings`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

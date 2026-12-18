---
id: same-file-stream-truncation
title: same-file-stream-truncation
description: "Connected Node read and write streams use the same file with truncating flags."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

Two directly connected Node filesystem streams open the same proven path. The reader uses default read options or a known literal encoding. The destination uses the default truncating mode or explicitly sets `w` or `w+`. It can discard the source before the read finishes.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Write to a distinct temporary file and replace the source after the operation succeeds. Choose naming, permissions and replacement behavior for your application.

---
id: python-file-not-closed
title: python-file-not-closed
description: "A Python function returns the contents of a locally opened file without closing its handle."
checker: reliability
group: "Source rules"
impact: medium
fixable: manual
---

## What it flags

A locally opened handle must be closed after reading. The rule checks a direct call to the built-in open followed by returning the file contents with read or readlines. Returning the handle itself conveys ownership to the caller. Handles assigned to a global or nonlocal binding remain reachable outside the function.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

---
id: js-fixed-regexp-in-loop
title: js-fixed-regexp-in-loop
description: "A stateless RegExp is repeatedly constructed from fixed arguments."
checker: performance
group: "Source checks"
impact: low
fixable: manual
---

## What it flags

Repeated work constructs a `RegExp` from a fixed string and optional fixed flags and immediately calls `test()` or `exec()`. Loadwise checks patterns up to 1,024 characters against the syntax supported by its Node.js runtime. The finding appears with `--all-findings`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Measure the allocation cost before reusing the expression. Engines can cache compiled patterns. The rule skips global and sticky expressions because a fresh object resets their `lastIndex`.

## Version compatibility

When rolling back to a Loadwise version released before this rule, remove `js-fixed-regexp-in-loop` from `rules` and `overrides` in `loadwise.config.json` first. Older versions reject rule IDs they do not recognize, including entries set to `off`.
